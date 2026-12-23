package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/gocolly/colly/v2"
)

type pageTransportFunc func(*http.Request) (*http.Response, error)

func (f pageTransportFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestCollyCleanupAndSameHostRedirect(t *testing.T) {
	transport := pageTransportFunc(func(req *http.Request) (*http.Response, error) {
		response := &http.Response{StatusCode: 200, Header: make(http.Header), Request: req}
		var body string
		switch req.URL.String() {
		case "http://example.org/robots.txt", "https://example.org/robots.txt":
			body = "User-agent: *\nDisallow: /blocked\n"
		case "http://example.org/start":
			response.StatusCode = 301
			response.Header.Set("Location", "https://example.org/article")
		case "https://example.org/article":
			response.Header.Set("Content-Type", "text/html; charset=utf-8")
			body = `<html><body><nav>remove nav</nav><main>
				<h1>Application details</h1><p>See <a href="https://example.net">the role</a>.</p>
				<p hidden>remove hidden</p><p style="display: none">remove style</p>
				<script>remove script</script><p>Office&nbsp;location</p>
				<table><thead><tr><th>Country</th><th>City</th></tr></thead>
				<tbody><tr><td>Nigeria</td><td>Lagos<br>Victoria Island</td></tr></tbody></table>
				</main><footer>remove footer</footer></body></html>`
		case "https://example.org/redirect-blocked":
			response.StatusCode = 302
			response.Header.Set("Location", "/blocked")
		default:
			t.Errorf("unexpected request %s", req.URL)
		}
		response.Body = io.NopCloser(strings.NewReader(body))
		return response, nil
	})
	page, err := collectPage(context.Background(), transport, "http://example.org/start")
	if err != nil {
		t.Fatal(err)
	}
	if page.FinalURL != "https://example.org/article" {
		t.Errorf("final page URL = %q", page.FinalURL)
	}
	for _, want := range []string{"# Application details", "See the role.", "Office location", "| Country", "Lagos Victoria Island"} {
		if !strings.Contains(page.Data, want) {
			t.Errorf("missing %q in %q", want, page.Data)
		}
	}
	for _, unwanted := range []string{"remove ", "https://example.net", "<br>", "\n\n\n"} {
		if strings.Contains(page.Data, unwanted) {
			t.Errorf("unexpected %q in %q", unwanted, page.Data)
		}
	}
	if _, err := collectPage(context.Background(), transport, "https://example.org/redirect-blocked"); !errors.Is(err, colly.ErrRobotsTxtBlocked) {
		t.Fatalf("robots redirect error = %v", err)
	}
}
