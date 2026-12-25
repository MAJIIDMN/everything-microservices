// Package audit compares what the modules know about the same purchase. No transaction spans
// them, so only a look at all of them can prove that they agree. It reads every schema, with the
// rights of the database owner, and changes nothing.
//
// Payments may have a database of its own, and two databases have no common moment. So the audit
// looks at payments, then at the core, and at payments again. What is the same in both looks was
// the same all the time in between, also when the core was read. An order whose payments differ
// between the two looks is in motion. It is listed and not judged.
//
// The recommendations service has a copy that events fill. The audit looks at it before it looks at
// the core. So whatever the copy lacks is an event that the core knows of already, and the courses
// in these events are not compared.
package audit

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
)

// Report is what the audit found.
type Report struct {
	Orders, Payments, Enrolments int
	Events                       int      // that a listener has not handled yet
	Behind                       int      // events that the recommendations service has not handled yet
	Moving                       []string // orders that wait for a payment, an event or a refund
	Mismatches                   []string
	NoBroker                     bool // so nobody knows whether there are dead letters
}

// Err returns an error when something does not fit together.
func (r Report) Err() error {
	switch {
	case len(r.Mismatches) > 0:
		return fmt.Errorf("%d mismatches", len(r.Mismatches))
	case r.NoBroker:
		return fmt.Errorf("the databases fit together, but %w", messaging.ErrNoBroker)
	}
	return nil
}

func (r Report) String() string {
	var text strings.Builder
	fmt.Fprintf(&text, "%d orders, %d payments, %d active enrolments\n", r.Orders, r.Payments, r.Enrolments)
	fmt.Fprintf(&text, "%d events on their way\n%d orders in motion\n", r.Events, len(r.Moving))
	for _, line := range r.Moving[:min(len(r.Moving), 20)] {
		fmt.Fprintf(&text, "  %s\n", line)
	}
	if r.Behind > 0 {
		fmt.Fprintf(&text, "%d events wait for the recommendations service\n", r.Behind)
	}
	fmt.Fprintf(&text, "%d mismatches\n", len(r.Mismatches))
	for _, line := range r.Mismatches {
		fmt.Fprintf(&text, "  %s\n", line)
	}
	if r.NoBroker {
		text.WriteString("the broker does not answer, so dead letters are missing here\n")
	}
	return text.String()
}

// The checks share temporary tables, which end with the connection.
//
// An order in motion may look wrong for a moment: the money is here and the course is not. So
// these orders are listed and not judged, and neither are courses with events on their way.
//
// An event is on its way until each of its listeners has noted it. The databases know that without
// a look at the broker: the event is in an outbox, and its id is missing in an inbox.
const tables = `
SET LOCAL jit = off; -- compiling these small queries takes longer than running them

CREATE TEMPORARY TABLE waiting AS
	SELECT sent.* FROM (
		SELECT * FROM catalog.outbox UNION ALL SELECT * FROM ordering.outbox
		UNION ALL SELECT * FROM audit_outbox UNION ALL SELECT * FROM learning.outbox) AS sent
	WHERE published_at IS NULL OR EXISTS (SELECT FROM audit_listeners AS listener WHERE listener.type = sent.type
		AND NOT CASE module
			WHEN 'catalog' THEN EXISTS (SELECT FROM catalog.inbox WHERE event_id = sent.id)
			WHEN 'ordering' THEN EXISTS (SELECT FROM ordering.inbox WHERE event_id = sent.id)
			WHEN 'payments' THEN EXISTS (SELECT FROM audit_inbox WHERE event_id = sent.id)
			WHEN 'learning' THEN EXISTS (SELECT FROM learning.inbox WHERE event_id = sent.id)
			WHEN 'recommendations' THEN EXISTS (SELECT FROM recommendations.inbox WHERE event_id = sent.id)
		END);

CREATE TEMPORARY TABLE changed AS
	(TABLE audit_payments_before EXCEPT TABLE audit_payments) UNION (TABLE audit_payments EXCEPT TABLE audit_payments_before);

CREATE TEMPORARY TABLE moving AS
	SELECT id, status FROM ordering.orders
	WHERE status IN ('paid', 'refund_pending')
		OR payment_status = 'processing'
		OR EXISTS (SELECT FROM audit_payments AS payments WHERE order_id = orders.id
			AND (status = 'processing' OR refund_requested_at IS NOT NULL AND status <> 'refunded'))
		OR id IN (SELECT order_id FROM changed)
		OR 'order:' || id IN (SELECT payload->>'subject' FROM waiting);

CREATE TEMPORARY TABLE settled AS
	SELECT * FROM ordering.orders WHERE id NOT IN (SELECT id FROM moving);

-- The shop never asks who owns a course, so learning has no index for it. The checks ask for each course.
CREATE TEMPORARY TABLE owners AS SELECT course_id, user_id, order_id FROM learning.enrolments WHERE status = 'active';
CREATE INDEX ON owners (course_id);
ANALYZE owners;

CREATE TEMPORARY TABLE quiet_courses AS
	SELECT * FROM catalog.courses
	WHERE 'course:' || id NOT IN (SELECT payload->>'subject' FROM waiting)
		AND id::text NOT IN (SELECT jsonb_array_elements_text(payload->'data'->'course_ids') FROM waiting
			WHERE type IN ('EnrolmentGranted', 'EnrolmentRevoked'));`

// The same for the copy of the recommendations service. It has its own list of events: while the
// service is away, the other checks go on.
const copyTables = `
CREATE INDEX ON audit_copy_purchases (course_id);
ANALYZE audit_copy_purchases;
CREATE TEMPORARY TABLE behind AS
	SELECT sent.* FROM (SELECT * FROM catalog.outbox UNION ALL SELECT * FROM learning.outbox) AS sent
	WHERE type IN (SELECT type FROM audit_listeners WHERE module = 'recommendations')
		AND id NOT IN (SELECT event_id FROM audit_copy_inbox);

CREATE TEMPORARY TABLE copied_courses AS
	SELECT * FROM quiet_courses
	WHERE 'course:' || id NOT IN (SELECT payload->>'subject' FROM behind)
		AND id::text NOT IN (SELECT jsonb_array_elements_text(payload->'data'->'course_ids') FROM behind
			WHERE type IN ('EnrolmentGranted', 'EnrolmentRevoked'));`

var copyChecks = []check{
	{"course that the recommendations service knows differently", differentCourse("copied_courses", "audit_copy")},
	{"course with other buyers in the recommendations service",
		`SELECT id FROM copied_courses AS course WHERE EXISTS (
			(SELECT user_id, order_id FROM owners WHERE course_id = course.id)
			EXCEPT (SELECT user_id, order_id FROM audit_copy_purchases WHERE course_id = course.id AND NOT revoked))
			OR sales <> (SELECT count(*) FROM audit_copy_purchases WHERE course_id = course.id AND NOT revoked)`},
}

// differentCourse compares the courses of the catalogue with a copy.
func differentCourse(courses, copied string) string {
	return `SELECT course.id FROM ` + courses + ` AS course LEFT JOIN ` + copied + ` AS copy ON copy.id = course.id
		WHERE course.status <> 'draft' AND
			(course.title, course.price_minor, course.status, course.version, course.sales, course.rating_count, course.rating_avg)
			IS DISTINCT FROM (copy.title, copy.price_minor, copy.status, copy.version, copy.sales, copy.rating_count, copy.rating_avg)`
}

type check struct{ problem, sql string }

// Each check selects the ids of what is wrong.
var checks = []check{
	{"completed order without its money",
		`SELECT id FROM settled WHERE status = 'completed' AND NOT EXISTS (SELECT FROM audit_payments AS payments
			WHERE payments.id = settled.payment_id AND order_id = settled.id AND payments.status = 'captured'
				AND amount_minor = total_minor AND payments.currency = settled.currency)`},
	{"money is kept for an order that is not completed",
		`SELECT id FROM settled WHERE status <> 'completed'
			AND EXISTS (SELECT FROM audit_payments AS payments WHERE order_id = settled.id AND payments.status = 'captured')`},
	{"completed order without all of its courses",
		`SELECT DISTINCT settled.id FROM settled JOIN ordering.order_lines ON order_id = settled.id
			LEFT JOIN learning.enrolments ON enrolments.order_id = settled.id AND enrolments.course_id = order_lines.course_id
				AND enrolments.user_id = settled.user_id AND enrolments.payment_id = settled.payment_id
			WHERE settled.status = 'completed' AND enrolments.status IS DISTINCT FROM 'active'`},
	{"access without a completed order",
		`SELECT course_id FROM learning.enrolments LEFT JOIN ordering.orders ON orders.id = order_id
			WHERE enrolments.status = 'active' AND (orders.id IS NULL
				OR orders.status <> 'completed' AND orders.id NOT IN (SELECT id FROM moving))`},
	{"order that shows another state of its payment",
		`SELECT settled.id FROM settled LEFT JOIN audit_payments AS payments ON payments.id = settled.payment_id
			WHERE settled.payment_status IS DISTINCT FROM payments.status
				AND NOT (settled.payment_status = 'failed' AND payments.id IS NULL)`}, // it never reached payments
	{"payment of an order that does not exist",
		`SELECT id FROM audit_payments_before WHERE order_id NOT IN (SELECT id FROM ordering.orders)`},
	{"order whose lines do not add up",
		`SELECT orders.id FROM ordering.orders LEFT JOIN ordering.order_lines ON order_id = orders.id
			GROUP BY orders.id HAVING coalesce(sum(price_minor), 0) <> total_minor`},
	{"order for a course that does not exist",
		`SELECT order_id FROM ordering.order_lines WHERE course_id NOT IN (SELECT id FROM catalog.courses)`},
	{"course with a wrong number of sales",
		`SELECT id FROM quiet_courses WHERE sales <> (SELECT count(*) FROM owners WHERE course_id = quiet_courses.id)`},
	{"course with a wrong rating",
		`SELECT quiet_courses.id FROM quiet_courses CROSS JOIN LATERAL (
				SELECT count(*) AS number, round(avg(rating), 2) AS average FROM learning.reviews WHERE course_id = quiet_courses.id) AS reviews
			WHERE rating_count <> number OR rating_avg IS DISTINCT FROM average`},
	{"course that recommendations knows differently", differentCourse("quiet_courses", "recommendations.courses")},
}

// Sources says where the data is.
type Sources struct {
	DatabaseURL                string // of the core
	PaymentsDatabaseURL        string // of the payments service, "" without one
	RecommendationsDatabaseURL string // of the recommendations service, "" without one
	Bus                        *messaging.Bus
}

// Run looks at the databases and at the dead letters.
func Run(ctx context.Context, from Sources) (Report, error) {
	var report Report
	letters, err := from.Bus.DeadLetters(ctx)
	if errors.Is(err, messaging.ErrNoBroker) {
		report.NoBroker = true // an outage is when somebody needs the rest most
	} else if err != nil {
		return Report{}, fmt.Errorf("dead letters: %w", err)
	}
	for _, letter := range letters {
		report.Mismatches = append(report.Mismatches,
			fmt.Sprintf("dead letter: %s failed on %s %s: %s", letter.Listener, letter.Event.Type, letter.Event.ID, letter.Reason))
	}
	pool, err := database.Open(from.DatabaseURL, "", 1)
	if err != nil {
		return Report{}, err
	}
	defer pool.Close()
	core, err := pool.Acquire(ctx) // the temporary tables belong to one connection
	if err != nil {
		return Report{}, err
	}
	defer core.Release()

	payments, err := database.Open(cmp.Or(from.PaymentsDatabaseURL, from.DatabaseURL), "", 1)
	if err != nil {
		return Report{}, err
	}
	defer payments.Close()
	inService, err := worksInService(ctx, core, payments, from.PaymentsDatabaseURL != "")
	if err != nil {
		return Report{}, err
	}
	if !inService && from.PaymentsDatabaseURL != "" {
		if payments, err = database.Open(from.DatabaseURL, "", 1); err != nil {
			return Report{}, err
		}
		defer payments.Close()
	}

	if _, err := core.Exec(ctx, "CREATE TEMPORARY TABLE audit_listeners (type text, module text)"); err != nil {
		return Report{}, err
	}
	for _, s := range from.Bus.Subscriptions() {
		if _, err := core.Exec(ctx, "INSERT INTO audit_listeners VALUES ($1, $2)", s.EventType, s.Consumer); err != nil {
			return Report{}, err
		}
	}
	if err := look(ctx, payments, core, "audit_payments_before"); err != nil {
		return Report{}, err
	}
	hasCopy, err := lookAtCopy(ctx, from.RecommendationsDatabaseURL, core)
	if err != nil {
		return Report{}, fmt.Errorf("the recommendations service: %w", err)
	}
	// The first query of this transaction fixes what it sees of the core.
	err = pgx.BeginTxFunc(ctx, core, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT FROM ordering.orders LIMIT 1"); err != nil {
			return err
		}
		if err := look(ctx, payments, tx, "audit_payments", "audit_outbox", "audit_inbox"); err != nil {
			return err
		}
		return report.compare(ctx, tx, hasCopy)
	})
	if err != nil {
		return Report{}, err
	}
	if state, err := stateOfPayments(ctx, core); err != nil || (state == "away") != inService {
		return Report{}, errors.Join(err, errMoving)
	}
	return report, nil
}

var errMoving = errors.New("payments is moving between the core and its service. Finish the cut-over, then look again")

type row interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func stateOfPayments(ctx context.Context, db row) (state string, err error) {
	err = db.QueryRow(ctx, "SELECT state FROM payments.ownership").Scan(&state)
	return state, err
}

// worksInService tells which database holds the truth about payments. Two owners at once would be
// the worst mistake of a cut-over, because both could take money.
func worksInService(ctx context.Context, core, service row, hasService bool) (bool, error) {
	inCore, err := stateOfPayments(ctx, core)
	if err != nil {
		return false, err
	}
	inService := "away"
	if hasService {
		if inService, err = stateOfPayments(ctx, service); err != nil {
			return false, err
		}
	} else if inCore == "away" {
		return false, errors.New("payments works in its service, so MARKET_PAYMENTS_DATABASE_URL is needed")
	}
	switch inCore + " " + inService {
	case "here away":
		return false, nil
	case "away here":
		return true, nil
	case "here here":
		return false, errors.New("payments works in two places at once")
	}
	return false, errMoving
}

type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	CopyFrom(ctx context.Context, table pgx.Identifier, columns []string, rows pgx.CopyFromSource) (int64, error)
}

// lookAtCopy returns false when there is no service, or when it has not got its copy yet.
func lookAtCopy(ctx context.Context, url string, core querier) (bool, error) {
	if url == "" {
		return false, nil
	}
	service, err := database.Open(url, "", 1)
	if err != nil {
		return false, err
	}
	defer service.Close()
	var filled bool
	if err := service.QueryRow(ctx, "SELECT EXISTS (SELECT FROM recommendations.filled)").Scan(&filled); err != nil || !filled {
		return false, err
	}
	return true, look(ctx, service, core, "audit_copy", "audit_copy_purchases", "audit_copy_inbox")
}

// What the audit reads of the services. The types are here, because the core may have given its own
// tables up, see `market retire`.
var copied = map[string]struct {
	from    string
	columns []string
}{
	"audit_payments_before": {"payments.payments", paymentColumns},
	"audit_payments":        {"payments.payments", paymentColumns},
	"audit_outbox": {"payments.outbox", []string{"id uuid", "type text", "payload jsonb", "occurred_at timestamptz",
		"published_at timestamptz", "attempts integer", "next_attempt_at timestamptz"}},
	"audit_inbox": {"payments.inbox", []string{"event_id uuid"}},
	"audit_copy": {"recommendations.courses", []string{"id uuid", "title text", "price_minor integer", "status text",
		"version integer", "sales integer", "rating_count integer", "rating_avg numeric(3, 2)"}},
	"audit_copy_purchases": {"recommendations.purchases", []string{"course_id uuid", "user_id uuid", "order_id uuid", "revoked boolean"}},
	"audit_copy_inbox":     {"recommendations.inbox", []string{"event_id uuid"}},
}

var paymentColumns = []string{"id uuid", "order_id uuid", "amount_minor bigint", "currency text", "status text", "refund_requested_at timestamptz"}

// look copies tables of a service, as they are at one moment, into temporary tables of the core.
func look(ctx context.Context, service *pgxpool.Pool, core querier, tables ...string) error {
	return pgx.BeginTxFunc(ctx, service, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		for _, table := range tables {
			source := copied[table]
			if _, err := core.Exec(ctx, "CREATE TEMPORARY TABLE "+table+" ("+strings.Join(source.columns, ", ")+")"); err != nil {
				return err
			}
			names := make([]string, len(source.columns))
			for i, column := range source.columns {
				names[i], _, _ = strings.Cut(column, " ")
			}
			rows, err := tx.Query(ctx, "SELECT "+strings.Join(names, ", ")+" FROM "+source.from)
			if err != nil {
				return err
			}
			_, err = core.CopyFrom(ctx, pgx.Identifier{table}, names, rows)
			rows.Close()
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *Report) compare(ctx context.Context, tx pgx.Tx, hasCopy bool) error {
	if _, err := tx.Conn().PgConn().Exec(ctx, tables).ReadAll(); err != nil {
		return err
	}
	err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM ordering.orders), (SELECT count(*) FROM audit_payments),
		(SELECT count(*) FROM learning.enrolments WHERE status = 'active'), (SELECT count(*) FROM waiting)`).
		Scan(&r.Orders, &r.Payments, &r.Enrolments, &r.Events)
	if err != nil {
		return err
	}
	if r.Moving, err = lines(ctx, tx, `SELECT id || ' ' || status FROM moving ORDER BY id`); err != nil {
		return err
	}
	all := checks
	if hasCopy {
		if _, err := tx.Conn().PgConn().Exec(ctx, copyTables).ReadAll(); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM behind").Scan(&r.Behind); err != nil {
			return err
		}
		all = slices.Concat(checks, copyChecks)
	}
	for _, check := range all {
		found, err := lines(ctx, tx, "SELECT id::text FROM ("+check.sql+") AS wrong (id) ORDER BY 1")
		if err != nil {
			return fmt.Errorf("%s: %w", check.problem, err)
		}
		for _, id := range found {
			r.Mismatches = append(r.Mismatches, check.problem+": "+id)
		}
	}
	return nil
}

func lines(ctx context.Context, tx pgx.Tx, sql string) ([]string, error) {
	rows, err := tx.Query(ctx, sql)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
