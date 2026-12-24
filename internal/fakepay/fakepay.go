// Package fakepay is a payment provider that moves no money. The token decides what happens to a
// charge. It runs next to the application and never in public.
package fakepay

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"
)

type Charge struct {
	ID          string  `json:"id"`
	Reference   string  `json:"reference"`
	AmountMinor int64   `json:"amount_minor"`
	Currency    string  `json:"currency"`
	Status      string  `json:"status"`
	FailureCode *string `json:"failure_code"`
}

// outcome is what becomes of a charge after a while.
type outcome struct {
	after       time.Duration
	status      string
	failureCode *string
	silent      bool // no webhook
}

var (
	declined = "card_declined"
	outcomes = map[string]outcome{
		"tok_ok":           {after: 200 * time.Millisecond, status: "captured"},
		"tok_declined":     {after: 200 * time.Millisecond, status: "failed", failureCode: &declined},
		"tok_slow":         {after: 8 * time.Second, status: "captured"},
		"tok_lost_webhook": {after: 200 * time.Millisecond, status: "captured", silent: true},
	}
	refund = outcome{after: 200 * time.Millisecond, status: "refunded"}

	// The pauses before a webhook that was not accepted is sent again.
	retryAfter = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}
)

// Provider keeps its charges in memory.
//
// shortcut: a restart loses them, use a file once the provider has to survive one.
type Provider struct {
	webhookURL, webhookSecret string
	now                       func() time.Time
	http                      *http.Client

	mu        sync.Mutex
	charges   []*Charge
	refunding map[string]bool
	tasks     []task
	events    int
}

// task is work for later.
type task struct {
	due time.Time
	run func(ctx context.Context)
}

func New(webhookURL, webhookSecret string, now func() time.Time) *Provider {
	return &Provider{
		webhookURL:    webhookURL,
		webhookSecret: webhookSecret,
		now:           now,
		http:          &http.Client{Timeout: 5 * time.Second},
		refunding:     map[string]bool{},
	}
}

func (p *Provider) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /charges", p.create)
	mux.HandleFunc("GET /charges", p.find)
	mux.HandleFunc("POST /charges/{id}/refund", p.refund)
	return mux
}

// Charges returns a copy of all charges, for tests that count the money.
func (p *Provider) Charges() []Charge {
	p.mu.Lock()
	defer p.mu.Unlock()
	charges := make([]Charge, len(p.charges))
	for i, charge := range p.charges {
		charges[i] = *charge
	}
	return charges
}

func (p *Provider) create(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Charge
		Token string `json:"token"`
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&request)
	outcome, known := outcomes[request.Token]
	if err != nil || !known || request.AmountMinor <= 0 || request.Reference == "" {
		http.Error(w, "unknown token or invalid charge", http.StatusUnprocessableEntity)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	charge := p.search(func(c *Charge) bool { return c.Reference == request.Reference })
	if charge == nil { // a repeated reference returns the first charge
		charge = &Charge{
			ID:          fmt.Sprintf("ch_%d_%s", len(p.charges)+1, request.Reference),
			Reference:   request.Reference,
			AmountMinor: request.AmountMinor,
			Currency:    request.Currency,
			Status:      "processing",
		}
		p.charges = append(p.charges, charge)
		p.later(outcome.after, func(ctx context.Context) { p.finish(ctx, charge, outcome) })
	}
	reply(w, http.StatusCreated, charge)
}

func (p *Provider) find(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	charge := p.search(func(c *Charge) bool { return c.Reference == r.FormValue("reference") })
	if charge == nil {
		http.NotFound(w, r)
		return
	}
	reply(w, http.StatusOK, charge)
}

// refund pays a charge back once, however often it is called.
func (p *Provider) refund(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	charge := p.search(func(c *Charge) bool { return c.ID == r.PathValue("id") })
	if charge == nil {
		http.NotFound(w, r)
		return
	}
	if charge.Status != "captured" && charge.Status != "refunded" {
		http.Error(w, "nothing was captured", http.StatusConflict)
		return
	}
	if !p.refunding[charge.ID] {
		p.refunding[charge.ID] = true
		p.later(refund.after, func(ctx context.Context) { p.finish(ctx, charge, refund) })
	}
	reply(w, http.StatusOK, charge)
}

func reply(w http.ResponseWriter, status int, charge *Charge) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(charge) // it fails only when the client is gone
}

// search needs the lock, and so does later.
func (p *Provider) search(matches func(*Charge) bool) *Charge {
	if i := slices.IndexFunc(p.charges, matches); i >= 0 {
		return p.charges[i]
	}
	return nil
}

func (p *Provider) later(after time.Duration, run func(ctx context.Context)) {
	p.tasks = append(p.tasks, task{due: p.now().Add(after), run: run})
}

// Run works until ctx ends.
func (p *Provider) Run(ctx context.Context) {
	ticks := time.NewTicker(50 * time.Millisecond)
	defer ticks.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks.C:
			p.RunDue(ctx)
		}
	}
}

// RunDue does what is due by now, and what becomes due while it works.
func (p *Provider) RunDue(ctx context.Context) {
	for {
		p.mu.Lock()
		slices.SortStableFunc(p.tasks, func(a, b task) int { return a.due.Compare(b.due) })
		if len(p.tasks) == 0 || p.tasks[0].due.After(p.now()) {
			p.mu.Unlock()
			return
		}
		next := p.tasks[0]
		p.tasks = p.tasks[1:]
		p.mu.Unlock()
		next.run(ctx)
	}
}

func (p *Provider) finish(ctx context.Context, charge *Charge, o outcome) {
	p.mu.Lock()
	charge.Status, charge.FailureCode = o.status, o.failureCode
	p.events++
	event, _ := json.Marshal(map[string]any{ // these types always have a JSON form
		"id":           fmt.Sprintf("evt_%d_%s", p.events, charge.ID),
		"type":         "charge." + o.status,
		"charge_id":    charge.ID,
		"failure_code": o.failureCode,
		"created_at":   p.now().UTC(),
	})
	p.mu.Unlock()
	if !o.silent {
		p.deliver(ctx, event, 0)
	}
}

func (p *Provider) deliver(ctx context.Context, event []byte, attempt int) {
	err := p.send(ctx, event)
	if err == nil {
		return
	}
	slog.Warn("webhook not accepted", "attempt", attempt+1, "error", err)
	if attempt < len(retryAfter) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.later(retryAfter[attempt], func(ctx context.Context) { p.deliver(ctx, event, attempt+1) })
	}
}

func (p *Provider) send(ctx context.Context, event []byte) error {
	request, err := http.NewRequestWithContext(ctx, "POST", p.webhookURL, bytes.NewReader(event))
	if err != nil {
		return err
	}
	timestamp := strconv.FormatInt(p.now().Unix(), 10)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Provider-Timestamp", timestamp)
	request.Header.Set("X-Provider-Signature", Sign(p.webhookSecret, timestamp, event))
	response, err := p.http.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return fmt.Errorf("status %d", response.StatusCode)
	}
	return nil
}

// Sign returns the hex HMAC-SHA256 of the timestamp, a dot and the body.
func Sign(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}
