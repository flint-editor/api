package main

import (
	"reflect"
	"testing"
)

func TestACurlCommandBecomesARequest(t *testing.T) {
	r, left, err := ParseCurl(`curl -X POST 'https://api.example.com/v2/users?team=core' \
  -H 'Accept: application/json' -H "Content-Type: application/json" \
  -H 'Authorization: Bearer abc.def' --compressed -s \
  --data-raw '{"name":"Ada","tags":["a","b"]}'`)
	if err != nil || len(left) != 0 {
		t.Fatal(err, left)
	}
	if r.Method != "POST" || r.URL != "https://api.example.com/v2/users?team=core" {
		t.Errorf("%s %s", r.Method, r.URL)
	}
	if r.Headers != "Accept: application/json" {
		t.Errorf("headers %q", r.Headers)
	}
	if r.Auth != (Auth{Type: AuthBearer, Token: "abc.def"}) {
		t.Errorf("auth %+v", r.Auth)
	}
	if r.BodyType != BodyJSON || r.Body != "{\n  \"name\": \"Ada\",\n  \"tags\": [\n    \"a\",\n    \"b\"\n  ]\n}" {
		t.Errorf("body %s %q", r.BodyType, r.Body)
	}
	if !r.NoRedirects {
		t.Error("without -L the redirects are not followed")
	}
}

func TestCurlsOtherShapes(t *testing.T) {
	for cmd, want := range map[string][]string{
		"curl https://example.com/":                                                             {"GET", "https://example.com/", "", "", ""},
		"curl -L -I example.com":                                                                {"HEAD", "example.com", "", "", ""},
		"curl -d a=1 -d b=2 https://example.com/form":                                           {"POST", "https://example.com/form", "", BodyForm, "a=1\nb=2"},
		"curl -G -d q=flint --data-urlencode n=2 https://x.test/s":                              {"GET", "https://x.test/s?q=flint&n=2", "", "", ""},
		"curl -XPUT -H'X-A: 1' --url https://x.test/a -d 'plain' -H 'Content-Type: text/plain'": {"PUT", "https://x.test/a", "X-A: 1\nContent-Type: text/plain", BodyText, "plain"},
		"curl --request=DELETE https://x.test/a -o out.txt -m 5 -k":                             {"DELETE", "https://x.test/a", "", "", ""},
		"curl $'https://x.test/a\\tb' -A agent":                                                 {"GET", "https://x.test/a\tb", "User-Agent: agent", "", ""},
		"curl --json '{\"a\":1}' https://x.test/j":                                              {"POST", "https://x.test/j", "", BodyJSON, "{\n  \"a\": 1\n}"},
	} {
		r, _, err := ParseCurl(cmd)
		if err != nil {
			t.Errorf("%s: %v", cmd, err)
			continue
		}
		if got := []string{r.Method, r.URL, r.Headers, r.BodyType, r.Body}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", cmd, got, want)
		}
	}
	r, _, _ := ParseCurl("curl -u ada:secret https://x.test/")
	if r.Auth != (Auth{Type: AuthBasic, User: "ada", Password: "secret"}) {
		t.Errorf("basic auth %+v", r.Auth)
	}
	if _, left, _ := ParseCurl("curl -F file=@a.png https://x.test/up"); len(left) != 1 {
		t.Errorf("a multipart form is named as left out: %v", left)
	}
	for _, bad := range []string{"curl", "wget https://x.test", "curl -s", "curl 'https://x.test"} {
		if _, _, err := ParseCurl(bad); err == nil {
			t.Errorf("%q is read as a request", bad)
		}
	}
	if isCurl("https://example.com/curl") || !isCurl("  curl https://example.com") {
		t.Error("isCurl")
	}
}
