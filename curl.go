package main

// A curl command read into a request: pasted into a request tab's URL field, or given to More >
// Import curl. What curl would send is what the request says: the method, the URL, the headers,
// the body and the auth; options that do not change the request (-s, -v, --compressed, -o …)
// are left out.

import (
	"encoding/json"
	"fmt"
	"strings"
)

// isCurl says the text is a curl command, not a URL.
func isCurl(text string) bool {
	f := strings.Fields(text)
	return len(f) > 1 && (f[0] == "curl" || f[0] == "curl.exe")
}

// shellWords splits a command as a shell would: quotes, backslashes, $'…', and a backslash
// before a line break (or before the spaces a one-line field makes of it) joining the lines.
func shellWords(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	in := false // a word is being read
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s):
			i++
			if s[i] == '\n' || s[i] == '\r' || s[i] == ' ' || s[i] == '\t' {
				for i+1 < len(s) && (s[i+1] == '\n' || s[i+1] == ' ' || s[i+1] == '\t') {
					i++
				}
				if in {
					out, in = append(out, cur.String()), false
					cur.Reset()
				}
				continue
			}
			cur.WriteByte(s[i])
			in = true
		case c == '\'' || c == '"' || c == '$' && i+1 < len(s) && s[i+1] == '\'':
			ansi := c == '$'
			if ansi {
				i++
				c = '\''
			}
			in = true
			j := i + 1
			for ; j < len(s) && s[j] != c; j++ {
				if s[j] == '\\' && j+1 < len(s) && (c == '"' || ansi) {
					j++
					switch {
					case ansi && s[j] == 'n':
						cur.WriteByte('\n')
					case ansi && s[j] == 't':
						cur.WriteByte('\t')
					case ansi && s[j] == 'r':
						cur.WriteByte('\r')
					case c == '"' && !strings.ContainsRune("\"\\$`\n", rune(s[j])):
						cur.WriteByte('\\')
						cur.WriteByte(s[j])
					case s[j] == '\n':
					default:
						cur.WriteByte(s[j])
					}
					continue
				}
				cur.WriteByte(s[j])
			}
			if j >= len(s) {
				return nil, fmt.Errorf("a quote is not closed")
			}
			i = j
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if in {
				out, in = append(out, cur.String()), false
				cur.Reset()
			}
		default:
			cur.WriteByte(c)
			in = true
		}
	}
	if in {
		out = append(out, cur.String())
	}
	return out, nil
}

// curl's options that take a value and do not change the request
var curlSkipValue = map[string]bool{
	"-o": true, "--output": true, "-m": true, "--max-time": true, "--connect-timeout": true, "-w": true, "--write-out": true,
	"--retry": true, "--retry-delay": true, "--retry-max-time": true, "-x": true, "--proxy": true, "--cacert": true,
	"--cert": true, "--key": true, "-E": true, "-c": true, "--cookie-jar": true, "--resolve": true, "--max-redirs": true,
	"-D": true, "--dump-header": true, "--limit-rate": true, "-T": true, "--upload-file": true, "-K": true, "--config": true,
	"--interface": true, "--ciphers": true, "--proxy-user": true, "-U": true, "--noproxy": true, "--stderr": true,
	"--trace": true, "--trace-ascii": true, "-F": true, "--form": true, "--form-string": true,
}

// ParseCurl reads a curl command into a request of the HTTP kind. The second value lists what it
// left out because a request file cannot say it.
func ParseCurl(text string) (*Request, []string, error) {
	words, err := shellWords(strings.TrimSpace(text))
	if err != nil {
		return nil, nil, err
	}
	if len(words) < 2 || words[0] != "curl" && words[0] != "curl.exe" {
		return nil, nil, fmt.Errorf("not a curl command")
	}
	r := &Request{Kind: KindHTTP}
	var headers, data, left []string
	method, get, head, follow, jsonBody := "", false, false, false, false
	for i := 1; i < len(words); i++ {
		w := words[i]
		arg := func() string {
			if i+1 < len(words) {
				i++
				return words[i]
			}
			return ""
		}
		// --name=value, and -Xvalue / -Hvalue written as one word
		if strings.HasPrefix(w, "--") {
			if name, v, ok := strings.Cut(w, "="); ok {
				words = append(words[:i+1], append([]string{v}, words[i+1:]...)...)
				w = name
			}
		} else if len(w) > 2 && w[0] == '-' && strings.ContainsRune("XHdubAe", rune(w[1])) {
			words = append(words[:i+1], append([]string{w[2:]}, words[i+1:]...)...)
			w = w[:2]
		}
		switch w {
		case "-X", "--request":
			method = strings.ToUpper(arg())
		case "-H", "--header":
			headers = append(headers, arg())
		case "-d", "--data", "--data-raw", "--data-binary", "--data-ascii":
			data = append(data, arg())
		case "--data-urlencode":
			data = append(data, arg())
		case "--json":
			data = append(data, arg())
			jsonBody = true
		case "-u", "--user":
			user, pass, _ := strings.Cut(arg(), ":")
			r.Auth = Auth{Type: AuthBasic, User: user, Password: pass}
		case "-A", "--user-agent":
			headers = append(headers, "User-Agent: "+arg())
		case "-e", "--referer":
			headers = append(headers, "Referer: "+arg())
		case "-b", "--cookie":
			headers = append(headers, "Cookie: "+arg())
		case "--url":
			r.URL = arg()
		case "-G", "--get":
			get = true
		case "-I", "--head":
			head = true
		case "-L", "--location":
			follow = true
		default:
			switch {
			case curlSkipValue[w]:
				if w == "-F" || w == "--form" || w == "--form-string" {
					left = append(left, w+" "+arg()+" (a multipart form)")
				} else {
					arg()
				}
			case strings.HasPrefix(w, "-"):
				// a switch without a value (-s, -k, -v, --compressed, -sS …): nothing to keep
			case r.URL == "":
				r.URL = w
			}
		}
	}
	if r.URL == "" {
		return nil, nil, fmt.Errorf("the curl command has no URL")
	}
	body := strings.Join(data, "&")
	if get && body != "" { // -G: the data is the query
		sep := "?"
		if strings.Contains(r.URL, "?") {
			sep = "&"
		}
		r.URL += sep + body
		body = ""
	}
	contentType := ""
	var kept []string
	for _, h := range headers {
		name, value, ok := strings.Cut(h, ":")
		if !ok {
			continue
		}
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		switch strings.ToLower(name) {
		case "content-type":
			contentType = strings.ToLower(value)
		case "authorization":
			if tok, ok := strings.CutPrefix(value, "Bearer "); ok && r.Auth.Type == "" {
				r.Auth = Auth{Type: AuthBearer, Token: strings.TrimSpace(tok)}
				continue
			}
		}
		kept = append(kept, name+": "+value)
	}
	switch {
	case method != "":
		r.Method = method
	case head:
		r.Method = "HEAD"
	case body != "":
		r.Method = "POST"
	default:
		r.Method = "GET"
	}
	if body != "" {
		r.Body = body
		switch {
		case jsonBody || strings.Contains(contentType, "json") || contentType == "" && json.Valid([]byte(body)) && strings.ContainsAny(body[:1], "{["):
			r.BodyType = BodyJSON
			var pretty any
			if json.Unmarshal([]byte(body), &pretty) == nil {
				if b, err := json.MarshalIndent(pretty, "", "  "); err == nil {
					r.Body = string(b)
				}
			}
		case contentType == "" || strings.Contains(contentType, "x-www-form-urlencoded"):
			r.BodyType = BodyForm
			r.Body = strings.ReplaceAll(body, "&", "\n")
		default:
			r.BodyType = BodyText
		}
		// the body's kind says the Content-Type: the header is not kept twice
		if r.BodyType != BodyText {
			out := kept[:0]
			for _, h := range kept {
				if !strings.HasPrefix(strings.ToLower(h), "content-type:") {
					out = append(out, h)
				}
			}
			kept = out
		}
	}
	r.Headers = strings.Join(kept, "\n")
	r.NoRedirects = !follow
	return r, left, nil
}
