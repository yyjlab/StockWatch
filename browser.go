package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

//go:embed dist/probe.js
var probe string

// The WebDriver endpoint is internal. Never proxy this API to the UI.
type Browser struct {
	driver           string
	client           *http.Client
	session, current string
}

func newBrowser(driver string) *Browser {
	return &Browser{driver: strings.TrimSuffix(driver, "/"), client: &http.Client{Timeout: 40 * time.Second, CheckRedirect: noRedirect}}
}
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

var errBrowser = errors.New("浏览器未就绪，请检查 browser 容器后重试")

func (b *Browser) request(ctx context.Context, method, path string, data any, out any) error {
	var body io.Reader
	if data != nil {
		raw, e := json.Marshal(data)
		if e != nil {
			return e
		}
		body = bytes.NewReader(raw)
	}
	req, e := http.NewRequestWithContext(ctx, method, b.driver+path, body)
	if e != nil {
		return errBrowser
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, e := b.client.Do(req)
	if e != nil {
		return errBrowser
	}
	defer resp.Body.Close()
	var reply struct{ Value json.RawMessage }
	if json.NewDecoder(io.LimitReader(resp.Body, 128<<10)).Decode(&reply) != nil {
		return errBrowser
	}
	if resp.StatusCode != 200 {
		var status struct{ Error string }
		json.Unmarshal(reply.Value, &status)
		if status.Error == "invalid session id" {
			b.session = ""
			b.current = ""
		}
		return errBrowser
	}
	if out != nil && json.Unmarshal(reply.Value, out) != nil {
		return errBrowser
	}
	return nil
}
func (b *Browser) start(ctx context.Context) error {
	if b.session != "" {
		return nil
	}
	var sess struct{ SessionID string }
	caps := map[string]any{
		"browserName": "chrome", "pageLoadStrategy": "eager", "unhandledPromptBehavior": "dismiss and notify",
		"timeouts": map[string]int{"pageLoad": 25000, "script": 8000},
		"goog:chromeOptions": map[string]any{
			"args":  []string{"--user-data-dir=/home/seluser/stockwatch", "--window-size=1260,780", "--lang=zh-CN", "--disable-notifications", "--no-first-run"},
			"prefs": map[string]any{"credentials_enable_service": false, "profile.password_manager_enabled": false, "intl.accept_languages": "zh-CN,zh,en"},
		},
	}
	if b.request(ctx, "POST", "/session", map[string]any{"capabilities": map[string]any{"alwaysMatch": caps}}, &sess) != nil || sess.SessionID == "" {
		return errBrowser
	}
	b.session = "/session/" + url.PathEscape(sess.SessionID)
	return nil
}
func (b *Browser) close(ctx context.Context) {
	if b.session != "" {
		b.request(ctx, "DELETE", b.session, nil, nil)
	}
	b.session = ""
	b.current = ""
}
func (b *Browser) navigate(ctx context.Context, link string, keep bool) error {
	if keep && b.session != "" && link == b.current {
		var handle string
		if b.request(ctx, "GET", b.session+"/window", nil, &handle) == nil {
			return nil
		}
	}
	for i := 0; i < 2; i++ {
		if e := b.start(ctx); e != nil {
			return e
		}
		b.current = ""
		e := b.request(ctx, "POST", b.session+"/url", map[string]any{"url": link}, nil)
		if e == nil {
			b.current = link
			return nil
		}
		if b.session != "" {
			return errors.New("商品页打开失败或超时，请检查网络和链接")
		}
	}
	return errBrowser
}

func (b *Browser) probe(ctx context.Context, w Watch, manual bool) (Result, error) {
	var r Result
	if b.session == "" {
		return r, errBrowser
	}
	args := []any{w.Site, w.URL, w.Spec, w.Area, manual}
	data := map[string]any{"script": probe + "\nreturn inspectProduct(...arguments);", "args": args}
	if e := b.request(ctx, "POST", b.session+"/execute/sync", data, &r); e != nil {
		return r, e
	}
	return r, nil
}
func (b *Browser) check(ctx context.Context, w Watch) Result {
	if e := b.navigate(ctx, w.URL, false); e != nil {
		return Result{"unknown", e.Error()}
	}
	var last Result
	// Require two matching reads after navigation, never infer stock from a missing label.
	for i := 0; i < 6; i++ {
		select {
		case <-ctx.Done():
			return Result{"unknown", "检查中断"}
		case <-time.After(1500 * time.Millisecond):
		}
		r, e := b.probe(ctx, w, false)
		if e != nil {
			return Result{"unknown", "无法读取页面，请校对商品"}
		}
		if r.Status == "verify" {
			return r
		}
		if i > 0 && r == last && (r.Status == "available" || r.Status == "soldout") {
			return r
		}
		last = r
	}
	if last.Status == "unknown" && last.Detail != "" {
		return last
	}
	return Result{"unknown", "页面状态不稳定"}
}
