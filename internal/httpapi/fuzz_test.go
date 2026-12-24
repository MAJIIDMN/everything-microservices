package httpapi

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"
)

// Whatever a body holds, reading it ends with values inside of the limits or with a mistake.
func FuzzBody(f *testing.F) {
	for _, body := range []string{
		`{"text":"a","email":"ada@example.com","number":1,"id":"01890000-0000-7000-8000-000000000000","price":{"amount_minor":1,"currency":"USD"},"list":[{"text":"a"}],"at":"2026-01-01T00:00:00Z"}`,
		`null`, `[]`, `{"text":null}`, `{"text":"\u0000"}`, `{"text":"\ud800"}`, `{"number":1e400}`, `{"number":1.0}`, `{"text":"a","text":"b"}`, `{"list":[null]}`,
	} {
		f.Add([]byte(body))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		in, err := ParseBody(body)
		if err != nil {
			return
		}
		texts := []string{in.Text("text", 1, 5), in.Email("email")}
		number := in.Integer("number", 0, 100)
		in.ID("id")
		in.IDs("ids", 3)
		amount := in.Money("price")
		in.Time("at")
		if in.OptionalText("note") != nil {
			texts = append(texts, *in.OptionalText("note"))
		}
		list := in.List("list", 2)
		for _, item := range list {
			texts = append(texts, item.Text("text", 1, 5))
		}
		if in.Check() != nil {
			return
		}
		if utf8.RuneCountInString(texts[0]) > 5 || texts[0] == "" || number < 0 || number > 100 || amount.AmountMinor < 0 || len(list) > 2 {
			t.Errorf("accepted: %q %d %v %d", texts, number, amount, len(list))
		}
		for _, text := range texts {
			if !IsText(text) {
				t.Errorf("PostgreSQL cannot store %q", text)
			}
		}
	})
}

func FuzzQuery(f *testing.F) {
	for _, query := range []string{"", "q=go&limit=50", "limit=51", "limit=-1", "limit=99999999999999999999", "q=%00", "q=%ff", "q=%", "q=a;b", "limit=1&limit=2", "sort=price"} {
		f.Add(query)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		q, err := ReadQuery(&http.Request{URL: &url.URL{RawQuery: raw}})
		if err != nil {
			return
		}
		text, sort, page := q.Text("q", 1, 100), q.OneOf("sort", "newest", "price"), q.Page()
		q.ID("id")
		if q.Check() != nil {
			return
		}
		if page.Limit < 1 || page.Limit > 50 {
			t.Errorf("a page of %d", page.Limit)
		}
		if text != nil && (!IsText(*text) || utf8.RuneCountInString(*text) > 100) {
			t.Errorf("accepted %q", *text)
		}
		if sort != nil && *sort != "newest" && *sort != "price" {
			t.Errorf("accepted the order %q", *sort)
		}
	})
}

// The address of a client is a key of the rate limits. Only the gateway may say another one.
func FuzzForwardedAddress(f *testing.F) {
	for _, header := range []string{"", "203.0.113.7", "a, b", "203.0.113.7, 10.0.0.1", "::1", "[::1]:80", "\x00", strings.Repeat("a,", 100)} {
		f.Add(header)
	}
	f.Fuzz(func(t *testing.T, header string) {
		request := &http.Request{RemoteAddr: "198.51.100.1:5000", Header: http.Header{"X-Forwarded-For": {header}}}
		(&Server{Gateway: "10.0.0.2"}).findClient(request)
		if got := ClientAddress(request); got != "198.51.100.1" {
			t.Errorf("a client calls itself %q", got)
		}
		request.RemoteAddr = "10.0.0.2:5000"
		(&Server{Gateway: "10.0.0.2"}).findClient(request)
		_ = ClientAddress(request) // no panic
	})
}
