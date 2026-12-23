package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	markdown "github.com/JohannesKaufmann/html-to-markdown"
	"github.com/JohannesKaufmann/html-to-markdown/plugin"
	"github.com/PuerkitoBio/goquery"
	"github.com/gocolly/colly/v2"
	"github.com/temoto/robotstxt"
)

const (
	maxPageBytes     = 1 << 20
	maxPageMarkdown  = 8000
	scrapeUserAgent  = "Mozilla/5.0 (compatible; IrisBot/1.0)"
	maxPageRedirects = 5
)

var (
	markdownBlanks = regexp.MustCompile(`\n[\t \n]*\n`)
	hiddenStyle    = regexp.MustCompile(`(?i)(?:^|;)\s*(?:display\s*:\s*none|(?:content-)?visibility\s*:\s*hidden)\s*(?:!\s*important\s*)?(?:;|$)`)
	tableBreaks    = regexp.MustCompile(`[\t ]*(?:<br>[\t ]*)+`)
	pageWhitespace = strings.NewReplacer("\u200b", "", "\ufeff", "", "\u00a0", " ")
	publicIPv6     = netip.MustParsePrefix("2000::/3")
	specialIPs     = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("192.88.99.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("2001::/23"),
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("2002::/16"),
		netip.MustParsePrefix("3fff::/20"),
	}
)

// PublicHTTPSPageURL normalizes a search candidate. The scraper also checks the resolved IP at dial time.
func PublicHTTPSPageURL(raw string) (*url.URL, error) {
	target, err := publicPageURL(raw)
	if err != nil {
		return nil, err
	}
	if target.Scheme != "https" {
		return nil, errors.New("page URL must use HTTPS")
	}
	target.Fragment = ""
	target.RawFragment = ""
	return target, nil
}

func publicPageURL(raw string) (*url.URL, error) {
	if strings.ContainsAny(raw, "<>\\ \t\n\r") {
		return nil, errors.New("unsafe page URL")
	}
	target, err := url.Parse(raw)
	if err != nil || target.Opaque != "" || target.Hostname() == "" || target.User != nil {
		return nil, errors.New("invalid page URL")
	}
	if target.Scheme != "http" && target.Scheme != "https" {
		return nil, errors.New("page URL must use HTTP or HTTPS")
	}
	defaultPort := "80"
	if target.Scheme == "https" {
		defaultPort = "443"
	}
	if port := target.Port(); port != "" && port != defaultPort {
		return nil, errors.New("unsupported page port")
	}
	host := strings.ToLower(strings.TrimSuffix(target.Hostname(), "."))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return nil, errors.New("local page host")
	}
	if ip, err := netip.ParseAddr(host); err == nil && !publicPageIP(ip) {
		return nil, errors.New("nonpublic page address")
	}

	target.Host = host
	if strings.Contains(host, ":") {
		target.Host = "[" + host + "]"
	}
	if target.Path == "" {
		target.Path = "/"
	}
	return target, nil
}

func publicPageIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || (ip.Is6() && !publicIPv6.Contains(ip)) {
		return false
	}
	for _, prefix := range specialIPs {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func publicPageTransport() *http.Transport {
	return &http.Transport{DialContext: dialPublicPage}
}

func dialPublicPage(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || (port != "443" && port != "80") {
		return nil, errors.New("invalid HTTP dial address")
	}
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	var dialer net.Dialer
	var dialErr error = errors.New("page host has no public address")
	for _, ip := range addresses {
		if publicPageIP(ip) {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			dialErr = err
		}
	}
	return nil, dialErr
}

func validatePageRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxPageRedirects {
		return errors.New("too many page redirects")
	}
	target, err := publicPageURL(req.URL.String())
	if err != nil {
		return err
	}
	if !strings.EqualFold(target.Hostname(), strings.TrimSuffix(via[0].URL.Hostname(), ".")) {
		return errors.New("page redirect changed host")
	}
	return nil
}

func checkPageRobots(ctx context.Context, client *http.Client, target *url.URL) error {
	robotsURL := url.URL{Scheme: target.Scheme, Host: target.Host, Path: "/robots.txt"}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, robotsURL.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", scrapeUserAgent)
	response, err := client.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxPageBytes+1))
	if err != nil {
		return err
	}
	if len(body) > maxPageBytes {
		return errors.New("robots.txt exceeds size limit")
	}
	rules, err := robotstxt.FromStatusAndBytes(response.StatusCode, body)
	if err != nil {
		return err
	}
	path := target.EscapedPath()
	if path == "" {
		path = "/"
	}
	if target.RawQuery != "" {
		path += "?" + target.RawQuery
	}
	if !rules.TestAgent(path, scrapeUserAgent) {
		return colly.ErrRobotsTxtBlocked
	}
	return nil
}

func scrapeWithColly(ctx context.Context, targetURL string) (ScrapeWebPageOutput, error) {
	transport := publicPageTransport()
	defer transport.CloseIdleConnections()
	return collectPage(ctx, transport, targetURL)
}

func collectPage(ctx context.Context, transport http.RoundTripper, link string) (ScrapeWebPageOutput, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	target, err := publicPageURL(link)
	if err != nil {
		return ScrapeWebPageOutput{}, err
	}
	robots := &http.Client{Transport: transport, CheckRedirect: validatePageRedirect}
	if err := checkPageRobots(ctx, robots, target); err != nil {
		return ScrapeWebPageOutput{}, fmt.Errorf("check robots.txt: %w", err)
	}
	client := &http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if err := validatePageRedirect(req, via); err != nil {
			return err
		}
		return checkPageRobots(ctx, robots, req.URL)
	}}
	collector := colly.NewCollector(colly.StdlibContext(ctx), colly.UserAgent(scrapeUserAgent), colly.MaxBodySize(maxPageBytes))
	// Redirected pages need their own robots check through the bounded client.
	collector.IgnoreRobotsTxt = true
	collector.CacheDir = ""
	collector.Async = false
	collector.SetClient(client)
	var content *goquery.Selection
	var finalURL string
	collector.OnHTML("body", func(element *colly.HTMLElement) {
		contentType, _, _ := mime.ParseMediaType(element.Response.Headers.Get("Content-Type"))
		if contentType == "text/html" || contentType == "application/xhtml+xml" {
			content = mainPageContent(element.DOM)
			finalURL = element.Request.URL.String()
		}
	})
	if err := collector.Visit(target.String()); err != nil {
		return ScrapeWebPageOutput{}, fmt.Errorf("scrape page: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return ScrapeWebPageOutput{}, err
	}
	if content == nil {
		return ScrapeWebPageOutput{}, errors.New("no HTML body found")
	}
	cleaned := pageMarkdown(content)
	if cleaned == "" {
		return ScrapeWebPageOutput{}, errors.New("no page text found")
	}
	return ScrapeWebPageOutput{Data: cleaned, FinalURL: finalURL}, nil
}

func pageMarkdown(content *goquery.Selection) string {
	converter := markdown.NewConverter("", true, nil)
	converter.Use(plugin.Table())
	// Preserve inline text without link or formatting markup.
	converter.AddRules(markdown.Rule{
		Filter: []string{"a", "abbr", "b", "code", "del", "em", "font", "i", "ins", "kbd", "mark", "s", "samp", "small", "span", "strike", "strong", "sub", "sup", "u", "var"},
		Replacement: func(content string, _ *goquery.Selection, _ *markdown.Options) *string {
			return &content
		},
	})
	cleaned := pageWhitespace.Replace(converter.Convert(content))
	cleaned = tableBreaks.ReplaceAllString(cleaned, " ")
	cleaned = strings.TrimSpace(markdownBlanks.ReplaceAllString(cleaned, "\n\n"))
	characters := []rune(cleaned)
	return string(characters[:min(len(characters), maxPageMarkdown)])
}

func mainPageContent(body *goquery.Selection) *goquery.Selection {
	body.Find("script, style, link, meta, template, noscript, iframe, object, embed, canvas, svg, math, " +
		"picture, img, video, audio, source, track, nav, footer, aside, dialog, form, input, select, textarea, " +
		"[hidden], [inert], [aria-hidden=true], [role=navigation], [role=banner], [role=contentinfo], " +
		".breadcrumbs, .breadcrumb, .Breadcrumb, .Breadcrumbs, .header-anchor, .headerlink").Remove()
	body.Find("[style]").FilterFunction(func(_ int, element *goquery.Selection) bool {
		return hiddenStyle.MatchString(element.AttrOr("style", ""))
	}).Remove()
	body.Find("pre").Remove()
	body.ChildrenFiltered("header").Remove()
	for _, selector := range []string{"article", "[role='main']", "main", ".content", "#content", ".post-content", ".entry-content", ".article-content"} {
		main := body.Find(selector).First()
		if strings.TrimSpace(main.Text()) != "" {
			return main
		}
	}
	return body
}
