// Package audit compares what the modules know about the same purchase. No transaction spans
// them, so only a look at all of them can prove that they agree. It reads every schema, with the
// rights of the database owner, and changes nothing.
package audit

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
)

// Report is what one look at the database found.
type Report struct {
	Orders, Payments, Enrolments int
	Events                       int      // that a listener has not handled yet
	Moving                       []string // orders that wait for a payment, an event or a refund
	Mismatches                   []string
}

// Err returns an error when something does not fit together.
func (r Report) Err() error {
	if len(r.Mismatches) == 0 {
		return nil
	}
	return fmt.Errorf("%d mismatches", len(r.Mismatches))
}

func (r Report) String() string {
	var text strings.Builder
	fmt.Fprintf(&text, "%d orders, %d payments, %d active enrolments\n", r.Orders, r.Payments, r.Enrolments)
	fmt.Fprintf(&text, "%d events on their way\n%d orders in motion\n", r.Events, len(r.Moving))
	for _, line := range r.Moving[:min(len(r.Moving), 20)] {
		fmt.Fprintf(&text, "  %s\n", line)
	}
	fmt.Fprintf(&text, "%d mismatches\n", len(r.Mismatches))
	for _, line := range r.Mismatches {
		fmt.Fprintf(&text, "  %s\n", line)
	}
	return text.String()
}

// The checks share temporary tables, which end with the transaction.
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
		UNION ALL SELECT * FROM payments.outbox UNION ALL SELECT * FROM learning.outbox) AS sent
	WHERE published_at IS NULL OR EXISTS (SELECT FROM audit_listeners AS listener WHERE listener.type = sent.type
		AND NOT CASE module
			WHEN 'catalog' THEN EXISTS (SELECT FROM catalog.inbox WHERE event_id = sent.id)
			WHEN 'ordering' THEN EXISTS (SELECT FROM ordering.inbox WHERE event_id = sent.id)
			WHEN 'payments' THEN EXISTS (SELECT FROM payments.inbox WHERE event_id = sent.id)
			WHEN 'learning' THEN EXISTS (SELECT FROM learning.inbox WHERE event_id = sent.id)
			WHEN 'recommendations' THEN EXISTS (SELECT FROM recommendations.inbox WHERE event_id = sent.id)
		END);

CREATE TEMPORARY TABLE moving AS
	SELECT id, status FROM ordering.orders
	WHERE status IN ('paid', 'refund_pending')
		OR payment_status = 'processing'
		OR EXISTS (SELECT FROM payments.payments WHERE order_id = orders.id
			AND (status = 'processing' OR refund_requested_at IS NOT NULL AND status <> 'refunded'))
		OR 'order:' || id IN (SELECT payload->>'subject' FROM waiting);

CREATE TEMPORARY TABLE settled AS
	SELECT * FROM ordering.orders WHERE id NOT IN (SELECT id FROM moving);

CREATE TEMPORARY TABLE quiet_courses AS
	SELECT * FROM catalog.courses
	WHERE 'course:' || id NOT IN (SELECT payload->>'subject' FROM waiting)
		AND id::text NOT IN (SELECT jsonb_array_elements_text(payload->'data'->'course_ids') FROM waiting
			WHERE type IN ('EnrolmentGranted', 'EnrolmentRevoked'));`

// Each check selects the ids of what is wrong.
var checks = []struct{ problem, sql string }{
	{"completed order without its money",
		`SELECT id FROM settled WHERE status = 'completed' AND NOT EXISTS (SELECT FROM payments.payments
			WHERE payments.id = settled.payment_id AND order_id = settled.id AND payments.status = 'captured'
				AND amount_minor = total_minor AND payments.currency = settled.currency)`},
	{"money is kept for an order that is not completed",
		`SELECT id FROM settled WHERE status <> 'completed'
			AND EXISTS (SELECT FROM payments.payments WHERE order_id = settled.id AND payments.status = 'captured')`},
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
		`SELECT settled.id FROM settled LEFT JOIN payments.payments ON payments.id = settled.payment_id
			WHERE settled.payment_status IS DISTINCT FROM payments.status
				AND NOT (settled.payment_status = 'failed' AND payments.id IS NULL)`}, // it never reached payments
	{"payment of an order that does not exist",
		`SELECT id FROM payments.payments WHERE order_id NOT IN (SELECT id FROM ordering.orders)`},
	{"order whose lines do not add up",
		`SELECT orders.id FROM ordering.orders LEFT JOIN ordering.order_lines ON order_id = orders.id
			GROUP BY orders.id HAVING coalesce(sum(price_minor), 0) <> total_minor`},
	{"order for a course that does not exist",
		`SELECT order_id FROM ordering.order_lines WHERE course_id NOT IN (SELECT id FROM catalog.courses)`},
	{"course with a wrong number of sales",
		`SELECT id FROM quiet_courses WHERE sales <> (SELECT count(*) FROM learning.enrolments
			WHERE course_id = quiet_courses.id AND status = 'active')`},
	{"course with a wrong rating",
		`SELECT quiet_courses.id FROM quiet_courses CROSS JOIN LATERAL (
				SELECT count(*) AS number, round(avg(rating), 2) AS average FROM learning.reviews WHERE course_id = quiet_courses.id) AS reviews
			WHERE rating_count <> number OR rating_avg IS DISTINCT FROM average`},
	{"course that recommendations knows differently",
		`SELECT course.id FROM quiet_courses AS course LEFT JOIN recommendations.courses AS copy ON copy.id = course.id
			WHERE course.status <> 'draft' AND
				(course.title, course.price_minor, course.status, course.version, course.sales, course.rating_count, course.rating_avg)
				IS DISTINCT FROM (copy.title, copy.price_minor, copy.status, copy.version, copy.sales, copy.rating_count, copy.rating_avg)`},
}

// Run looks at one moment of the database, and at the dead letters.
func Run(ctx context.Context, url string, bus *messaging.Bus) (Report, error) {
	letters, err := bus.DeadLetters(ctx)
	if err != nil {
		return Report{}, fmt.Errorf("dead letters: %w", err)
	}
	db, err := database.Open(url, "", 1)
	if err != nil {
		return Report{}, err
	}
	defer db.Close()
	var report Report
	for _, letter := range letters {
		report.Mismatches = append(report.Mismatches,
			fmt.Sprintf("dead letter: %s failed on %s %s: %s", letter.Listener, letter.Event.Type, letter.Event.ID, letter.Reason))
	}
	// No access mode "read only", because that forbids the temporary tables as well.
	err = pgx.BeginTxFunc(ctx, db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "CREATE TEMPORARY TABLE audit_listeners (type text, module text)"); err != nil {
			return err
		}
		for _, s := range bus.Subscriptions() {
			if _, err := tx.Exec(ctx, "INSERT INTO audit_listeners VALUES ($1, $2)", s.EventType, s.Module); err != nil {
				return err
			}
		}
		if _, err := tx.Conn().PgConn().Exec(ctx, tables).ReadAll(); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM ordering.orders), (SELECT count(*) FROM payments.payments),
			(SELECT count(*) FROM learning.enrolments WHERE status = 'active'), (SELECT count(*) FROM waiting)`).
			Scan(&report.Orders, &report.Payments, &report.Enrolments, &report.Events)
		if err != nil {
			return err
		}
		if report.Moving, err = lines(ctx, tx, `SELECT id || ' ' || status FROM moving ORDER BY id`); err != nil {
			return err
		}
		for _, check := range checks {
			found, err := lines(ctx, tx, "SELECT id::text FROM ("+check.sql+") AS wrong (id) ORDER BY 1")
			if err != nil {
				return fmt.Errorf("%s: %w", check.problem, err)
			}
			for _, id := range found {
				report.Mismatches = append(report.Mismatches, check.problem+": "+id)
			}
		}
		return errDone
	})
	if !errors.Is(err, errDone) {
		return Report{}, err
	}
	return report, nil
}

// errDone rolls the transaction back, and the temporary tables with it.
var errDone = errors.New("done")

func lines(ctx context.Context, tx pgx.Tx, sql string) ([]string, error) {
	rows, err := tx.Query(ctx, sql)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
