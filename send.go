package main

// Sending: a Request with its variables filled becomes a Prepared request, which Do performs with
// net/http: a timeout, cancellation through the context, each redirect recorded.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	defaultTimeout = 30 // seconds
	maxRedirects   = 10
	maxBody        = 8 << 20 // bytes of a response body kept
)

// Prepared is a request ready to send.
type Prepared struct {
	Method   string
	URL      string
	Headers  []KV
	Body     []byte
	Timeout  time.Duration
	NoFollow bool

	// a gRPC request: URL is the address, Headers the metadata, Body the messages as JSON
	Kind string
	RPC  string // "package.Service/Method"
	TLS  string // TLSOn, TLSInsecure, TLSOff
}

// Hop is a redirect that was followed.
type Hop struct {
	Code     int
	Method   string
	URL      string
	Location string
}

// Response is what came back.
type Response struct {
	Method    string
	URL       string // the URL that answered (after redirects)
	Status    string // "200 OK"
	Code      int
	Proto     string
	Header    http.Header
	Body      []byte
	Truncated bool // the body was longer than maxBody
	Took      time.Duration
	Hops      []Hop
	At        time.Time

	// a gRPC call: Code and Status are the call's status ("0 OK"), Header the response's metadata
	GRPC     bool
	Stream   string          // unary, server streaming, client streaming, bidirectional streaming
	Message  string          // the status's message
	Messages []string        // the messages that came, as JSON
	Times    []time.Duration // when each came, from the call's start
	Trailer  http.Header
	Open     bool // messages may still come
}

// Prepare fills the request's variables and builds what is sent. missing are the variables that
// have no value: such a request is not sent.
func Prepare(r *Request, lookup Lookup) (p *Prepared, missing []string, err error) {
	seen := map[string]bool{}
	sub := func(s string) string {
		out, miss := Substitute(s, lookup)
		for _, m := range miss {
			if !seen[m] {
				seen[m] = true
				missing = append(missing, m)
			}
		}
		return out
	}
	p = &Prepared{Method: r.Method, NoFollow: r.NoRedirects, Kind: r.Kind}
	if p.Method == "" {
		p.Method = "GET"
	}
	p.Timeout = time.Duration(r.Timeout) * time.Second
	if r.Timeout <= 0 {
		p.Timeout = defaultTimeout * time.Second
	}
	raw := strings.ReplaceAll(strings.TrimSpace(sub(r.URL)), " ", "%20")
	has := func(name string) bool {
		for _, h := range p.Headers {
			if strings.EqualFold(h.Name, name) {
				return true
			}
		}
		return false
	}
	for _, h := range r.HeaderList() {
		p.Headers = append(p.Headers, KV{sub(h.Name), sub(h.Value)})
	}
	switch r.Auth.Type {
	case AuthBearer:
		if !has("Authorization") {
			p.Headers = append(p.Headers, KV{"Authorization", "Bearer " + sub(r.Auth.Token)})
		}
	case AuthBasic:
		if !has("Authorization") {
			cred := sub(r.Auth.User) + ":" + sub(r.Auth.Password)
			p.Headers = append(p.Headers, KV{"Authorization", "Basic " + base64.StdEncoding.EncodeToString([]byte(cred))})
		}
	}
	ctype := ""
	var gqlErr error
	if r.Kind == KindGraphQL {
		p.Body, gqlErr = graphqlBody(r, sub)
		ctype = "application/json"
		if !has("Accept") {
			p.Headers = append(p.Headers, KV{"Accept", "application/json"})
		}
	}
	switch r.BodyType {
	case BodyJSON:
		p.Body, ctype = []byte(sub(r.Body)), "application/json"
	case BodyText:
		p.Body, ctype = []byte(sub(r.Body)), "text/plain; charset=utf-8"
	case BodyForm:
		form := url.Values{}
		for _, l := range strings.Split(r.Body, "\n") {
			l = strings.TrimSpace(l)
			if l == "" || strings.HasPrefix(l, "#") {
				continue
			}
			k, v, _ := strings.Cut(l, "=")
			form.Add(sub(strings.TrimSpace(k)), sub(strings.TrimSpace(v)))
		}
		p.Body, ctype = []byte(form.Encode()), "application/x-www-form-urlencoded"
	}
	if r.Kind == KindGRPC {
		// the same variables, headers (the call's metadata) and auth; no URL to check
		p.Method, p.URL, p.RPC, p.TLS, p.Body = "GRPC", strings.TrimSpace(sub(r.URL)), strings.TrimPrefix(sub(r.RPC), "/"), r.TLS, []byte(sub(r.Body))
		if r.Timeout <= 0 {
			p.Timeout = 0 // a stream has no timeout of its own: CallGRPC gives a call without one the default
		}
		if len(missing) > 0 || p.URL != "" {
			return p, missing, nil
		}
		return p, nil, errors.New("the request has no address (host:port)")
	}
	if len(p.Body) > 0 && !has("Content-Type") {
		p.Headers = append(p.Headers, KV{"Content-Type", ctype})
	}
	if len(missing) > 0 {
		return p, missing, nil
	}
	if gqlErr != nil {
		return p, nil, gqlErr
	}
	u, perr := url.Parse(raw)
	if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return p, nil, fmt.Errorf("%q is not an http:// or https:// URL with a host", raw)
	}
	p.URL = u.String()
	return p, nil, nil
}

// graphqlBody is a GraphQL request's body: {"query", "variables", "operationName"}. Variables are
// filled in the variables JSON (not in the query text) and then take their declared types.
func graphqlBody(r *Request, sub func(string) string) ([]byte, error) {
	if strings.TrimSpace(r.Query) == "" {
		return nil, errors.New("the query is empty: tick a field in the builder, or write one")
	}
	doc, err := ParseQuery(r.Query)
	if err != nil {
		return nil, errors.New("the query does not parse: " + err.Error())
	}
	vars, err := ParseVars(sub(r.Variables))
	if err != nil {
		return nil, err
	}
	Coerce(vars, doc.Op)
	body := map[string]any{"query": r.Query}
	if len(vars.keys) > 0 {
		body["variables"] = json.RawMessage(vars.compact())
	}
	if doc.Op != nil && doc.Op.Name != "" {
		body["operationName"] = doc.Op.Name
	}
	return json.Marshal(body)
}

// Do sends it. ctx cancels it; the timeout covers the whole exchange, the body included.
func Do(ctx context.Context, p *Prepared) (*Response, error) {
	ctx, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, p.Method, p.URL, bytes.NewReader(p.Body))
	if err != nil {
		return nil, err
	}
	for _, h := range p.Headers {
		if strings.EqualFold(h.Name, "Host") {
			req.Host = h.Value
			continue
		}
		req.Header.Add(h.Name, h.Value)
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "flint-api/"+version)
	}
	var hops []Hop
	client := &http.Client{CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if p.NoFollow {
			return http.ErrUseLastResponse
		}
		prev := via[len(via)-1]
		hop := Hop{Method: prev.Method, URL: prev.URL.String(), Location: next.URL.String()}
		if next.Response != nil {
			hop.Code = next.Response.StatusCode
		}
		hops = append(hops, hop)
		if len(via) >= maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		return nil
	}}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return nil, sendError(ctx, err, p.Timeout)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil && len(body) == 0 {
		return nil, sendError(ctx, err, p.Timeout)
	}
	out := &Response{Method: resp.Request.Method, URL: resp.Request.URL.String(), Status: resp.Status, Code: resp.StatusCode,
		Proto: resp.Proto, Header: resp.Header, Body: body, Took: time.Since(start), Hops: hops, At: start}
	if len(body) > maxBody {
		out.Body, out.Truncated = body[:maxBody], true
	}
	return out, nil
}

// sendError says why a request failed in the user's words.
func sendError(ctx context.Context, err error, timeout time.Duration) error {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("timed out after %s", timeout)
	case errors.Is(ctx.Err(), context.Canceled):
		return errors.New("cancelled")
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// Curl is the request as a curl command; the values of secrets are shown as their {{names}}.
func (p *Prepared) Curl() string {
	q := shellQuote
	var b strings.Builder
	b.WriteString("curl")
	if p.Method != "GET" {
		b.WriteString(" -X " + p.Method)
	}
	if !p.NoFollow {
		b.WriteString(" -L")
	}
	b.WriteString(" " + q(p.URL))
	for _, h := range p.Headers {
		b.WriteString(" \\\n  -H " + q(h.Name+": "+h.Value))
	}
	if len(p.Body) > 0 {
		b.WriteString(" \\\n  --data-raw " + q(string(p.Body)))
	}
	return b.String()
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// headerNames is a response's header names in order.
func headerNames(h http.Header) []string {
	names := make([]string, 0, len(h))
	for k := range h {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// size is a byte count as people read it.
func size(n int) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

// took is a duration as people read it.
func took(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%d ms", d.Milliseconds())
	}
	return fmt.Sprintf("%.2f s", d.Seconds())
}
