package main

// The response as Markdown for the Response view (a doc view): the status, time and size, the
// redirects followed, then one of its parts (Body, Headers, Raw, Request, History), chosen with
// the links under the status. A link's target is "api:PART", which flint hands back as an event.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

const maxShown = 400 << 10 // bytes of a body drawn in the view

// exchange is a request that was sent and what came of it.
type exchange struct {
	path  string
	name  string
	shown *Prepared // what was sent, secrets as their names
	resp  *Response
	err   error
	kind  string // the request's kind (KindHTTP, KindGraphQL)
	curl  bool   // nothing was sent: the request as it would be, and as a curl command
}

// summary is the exchange in one line: "200 OK · 182 ms · 2.4 KB", or the error.
func (x *exchange) summary() string {
	if x.err != nil {
		return "Failed: " + x.err.Error()
	}
	return fmt.Sprintf("%s · %s · %s", x.resp.Status, took(x.resp.Took), size(len(x.resp.Body)))
}

// fence wraps text in a code fence longer than any run of backticks in it.
func fence(lang, text string) string {
	n := 3
	for run, i := 0, 0; i < len(text); i++ {
		if text[i] == '`' {
			if run++; run >= n {
				n = run + 1
			}
		} else {
			run = 0
		}
	}
	f := strings.Repeat("`", n)
	return f + lang + "\n" + strings.TrimRight(text, "\n") + "\n" + f + "\n"
}

func cell(s string) string {
	return strings.NewReplacer("|", "\\|", "\n", " ", "\r", " ").Replace(s)
}

// pretty is the body as it is drawn and the grammar that colors it.
func pretty(resp *Response) (text, lang string) {
	body := resp.Body
	if !utf8.Valid(body) {
		return fmt.Sprintf("(%s of binary data: not shown)", size(len(body))), "text"
	}
	ctype := strings.ToLower(resp.Header.Get("Content-Type"))
	lang = "text"
	switch {
	case strings.Contains(ctype, "json") || json.Valid(body) && len(bytes.TrimSpace(body)) > 0:
		var out bytes.Buffer
		if json.Indent(&out, body, "", "  ") == nil {
			body = out.Bytes()
		}
		lang = "json"
	case strings.Contains(ctype, "html"):
		lang = "html"
	case strings.Contains(ctype, "xml"):
		lang = "xml"
	case strings.Contains(ctype, "yaml"):
		lang = "yaml"
	}
	return clip(string(body)), lang
}

// clip cuts a text to what the view draws, at a line's end where it can.
func clip(s string) string {
	if len(s) <= maxShown {
		return s
	}
	s = s[:maxShown]
	for len(s) > 0 && !utf8.RuneStart(s[len(s)-1]) {
		s = s[:len(s)-1]
	}
	s = s[:len(s)-1]
	if i := strings.LastIndexByte(s, '\n'); i > maxShown/2 {
		s = s[:i]
	}
	return s + "\n… (the rest is not shown)"
}

// render is the Response view's document for an exchange and the part chosen.
func render(x *exchange, part string, history []*exchange) string {
	var b strings.Builder
	b.WriteString("## " + cell(x.name) + "\n\n")
	if x.curl {
		writeRequest(&b, x)
		return b.String()
	}
	if x.err != nil {
		fmt.Fprintf(&b, "**Failed** · %s\n\n", cell(x.err.Error()))
		if x.shown != nil && x.shown.URL != "" {
			b.WriteString(fence("text", x.shown.Method+" "+x.shown.URL))
		}
		return b.String()
	}
	r := x.resp
	fmt.Fprintf(&b, "**%s** · %s · %s · %s\n\n", r.Status, took(r.Took), size(len(r.Body)), r.Proto)
	b.WriteString("`" + strings.ReplaceAll(r.Method+" "+r.URL, "`", "%60") + "`\n")
	if len(r.Hops) > 0 {
		fmt.Fprintf(&b, "\nRedirects followed: %d\n\n", len(r.Hops))
		for _, h := range r.Hops {
			fmt.Fprintf(&b, "- `%d` `%s` → `%s`\n", h.Code, strings.ReplaceAll(h.URL, "`", "%60"), strings.ReplaceAll(h.Location, "`", "%60"))
		}
	}
	if r.Truncated {
		fmt.Fprintf(&b, "\nThe body is longer than %s: the rest was not read.\n", size(maxBody))
	}
	b.WriteString("\n")
	parts := []struct{ key, title string }{
		{"body", "Body"}, {"headers", fmt.Sprintf("Headers (%d)", len(r.Header))}, {"raw", "Raw"},
		{"request", "Request"}, {"history", fmt.Sprintf("History (%d)", len(history))},
	}
	for i, p := range parts {
		if i > 0 {
			b.WriteString(" · ")
		}
		if p.key == part {
			b.WriteString("**" + p.title + "**")
		} else {
			b.WriteString("[" + p.title + "](api:" + p.key + ")")
		}
	}
	b.WriteString("\n\n---\n\n")
	switch part {
	case "headers":
		b.WriteString("| Header | Value |\n|---|---|\n")
		for _, k := range headerNames(r.Header) {
			fmt.Fprintf(&b, "| %s | %s |\n", cell(k), cell(strings.Join(r.Header[k], ", ")))
		}
	case "raw":
		var raw strings.Builder
		raw.WriteString(r.Proto + " " + r.Status + "\n")
		for _, k := range headerNames(r.Header) {
			for _, v := range r.Header[k] {
				raw.WriteString(k + ": " + v + "\n")
			}
		}
		raw.WriteString("\n")
		if utf8.Valid(r.Body) {
			raw.WriteString(clip(string(r.Body)))
		} else {
			fmt.Fprintf(&raw, "(%s of binary data: not shown)", size(len(r.Body)))
		}
		b.WriteString(fence("text", raw.String()))
	case "request":
		writeRequest(&b, x)
	case "history":
		for i, h := range history {
			at := ""
			if h.resp != nil {
				at = " · " + h.resp.At.Format("15:04:05")
			}
			fmt.Fprintf(&b, "%d. [%s%s](api:history:%d)\n", i+1, cell(h.summary()), at, i)
		}
	default:
		if len(r.Body) == 0 {
			b.WriteString("The response has no body.\n")
		} else {
			if x.kind == KindGraphQL && writeGraphQL(&b, r) {
				break
			}
			text, lang := pretty(r)
			b.WriteString(fence(lang, text))
		}
	}
	return b.String()
}

// writeRequest is what was sent, and the same as a curl command (a code block has a Copy button).
func writeRequest(b *strings.Builder, x *exchange) {
	if x.shown == nil {
		return
	}
	var req strings.Builder
	req.WriteString(x.shown.Method + " " + x.shown.URL + "\n")
	for _, h := range x.shown.Headers {
		req.WriteString(h.Name + ": " + h.Value + "\n")
	}
	if len(x.shown.Body) > 0 {
		req.WriteString("\n" + clip(string(x.shown.Body)))
	}
	head := "Sent"
	if x.curl {
		head = "Not sent. The request as it would be sent"
	}
	b.WriteString(head + " (the values of secrets are not shown):\n\n" + fence("http", req.String()))
	b.WriteString("\nAs curl:\n\n" + fence("sh", x.shown.Curl()))
}
