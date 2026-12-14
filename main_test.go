package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sample() Input {
	return Input{Name: "酵母蛋白粉", URL: "https://item.jd.com/123456.html?from=share", Spec: "85%", Area: "南山区", Minutes: 10}
}
func TestProduct(t *testing.T) {
	for link, want := range map[string]string{
		sample().URL: "jd", "https://item.m.jd.com/product/121212.html": "jd",
		"https://item.taobao.com/item.htm?id=12&skuId=45":         "tb",
		"https://detail.tmall.com/item.htm?id=123":                "tb",
		"https://mobile.yangkeduo.com/goods.html?goods_id=63":     "pdd",
		"https://haohuo.jinritemai.com/views/product/item2?id=23": "dy",
		"http://item.jd.com/123.html":                             "", "https://item.jd.com.attacker.example/12.html": "",
		"https://user:pass@item.jd.com/12.html": "", "https://item.jd.com:8443/12.html": "",
		"https://item.jd.com/123.html/../xyz": "", "https://mobile.yangkeduo.com/goods.html?url=x": "",
		"https://127.0.0.1/123.html": "", "https://item.taobao.com/redirect?id=123": "",
	} {
		site, clean, e := product(link)
		if site != want || (e != nil) != (want == "") || strings.Contains(clean, "from=") {
			t.Errorf("%s -> %s %s %v", link, site, clean, e)
		}
	}
}
func setup(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "monitor.db")
	s, e := openStore(path)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.db.Close() })
	if e = s.update(func(s *State) error { return s.save(0, sample()) }); e != nil {
		t.Fatal(e)
	}
	return s, path
}
func TestTransitions(t *testing.T) {
	db, file := setup(t)
	if err := db.update(func(s *State) error {
		if s.due(100) != nil {
			t.Fatal("scheduled before login")
		}
		if s.save(0, sample()) == nil {
			t.Fatal("duplicate allowed")
		}
		s.Accounts["jd"] = Account{Status: "ready"}
		if s.due(100) == nil {
			t.Fatal("not scheduled")
		}
		for i, state := range []string{"soldout", "unknown", "verify", "available", "available"} {
			evt := s.record(s.Watches[0], Result{state, state}, 100)
			if state == "verify" {
				if s.due(9999) != nil || s.Watches[0].LastKnown != "soldout" {
					t.Fatal("verification reset inventory")
				}
				s.Accounts["jd"] = Account{Status: "ready"}
			}
			if (evt.ID > 0) != (i == 2 || i == 3) {
				t.Fatalf("unexpected notification at %d", i)
			}
		}
		if s.due(699) != nil || s.due(700) == nil {
			t.Fatal("wrong cadence")
		}
		old := s.Watches[0]
		in := sample()
		in.Spec = "90%"
		if e := s.save(old.ID, in); e != nil {
			return e
		}
		s.record(old, Result{"soldout", ""}, 800)
		if s.Watches[0].LastKnown != "" {
			t.Fatal("stale check overwrote new spec")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	db.db.Close()
	db2, e := openStore(file)
	if e != nil {
		t.Fatal(e)
	}
	defer db2.db.Close()
	v := db2.read()
	if len(v.Events) != 2 || v.Watches[0].Spec != "90%" || v.Accounts["jd"].Status != "ready" {
		t.Fatal("did not persist")
	}
}
func TestManualGate(t *testing.T) {
	db, _ := setup(t)
	blocked := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/session":
			io.WriteString(w, `{"value":{"sessionId":"abc"}}`)
		case "/session/abc/url":
			io.WriteString(w, `{"value":null}`)
		case "/session/abc/execute/sync":
			status := "ready"
			if blocked {
				status = "verify"
			}
			json.NewEncoder(w).Encode(map[string]any{"value": Result{Status: status}})
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer server.Close()
	app := App{store: db, browser: newBrowser(server.URL), proxy: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("leaked proxy credentials")
		}
		io.WriteString(w, "stub")
	})}
	handler := app.handler()
	var cookie *http.Cookie
	call := func(path, cmd string, allowed bool) int {
		method := "GET"
		if cmd != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, "http://127.0.0.1:8790/"+path, strings.NewReader(cmd))
		if allowed {
			req.Header.Set("X-StockWatch", "1")
			if cookie != nil {
				req.AddCookie(cookie)
			}
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		for _, c := range rr.Result().Cookies() {
			if c.Value != "" {
				cookie = c
			}
		}
		return rr.Code
	}
	cmd := `{"Action":"open","Site":"jd"}`
	if call("remote/vnc.html", "", true) != 403 || call("api", cmd, false) != 403 {
		t.Fatal("access leaked")
	}
	if call("api", cmd, true) != 200 || cookie == nil || call("remote/vnc.html", "", true) != 200 || call("remote/vnc.html", "", false) != 403 {
		t.Fatal("manual login failed")
	}
	app.tick(context.Background())
	if call("api", `{"Action":"confirm"}`, true) != 400 {
		t.Fatal("confirmed a challenge")
	}
	blocked = false
	if call("api", `{"Action":"confirm"}`, true) != 200 || call("remote/vnc.html", "", true) != 403 {
		t.Fatal("window remained open")
	}
	if db.read().Accounts["jd"].Status != "ready" {
		t.Fatal("not confirmed")
	}
	for _, origin := range []string{"https://unrelated.example", "null"} {
		r := httptest.NewRequest("GET", "http://127.0.0.1/api", nil)
		r.Header.Set("Origin", origin)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, r)
		if rr.Code != 403 {
			t.Error("allowed cross origin")
		}
	}
	app.password = "control-test-value"
	if app2 := app.handler(); app2 == nil || call("api", "", true) != 401 {
		t.Fatal("auth required")
	}
}
func TestDelivery(t *testing.T) {
	db, _ := setup(t)
	forwarded := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		if body["token"] != "test-fixture" || !strings.Contains(body["content"], "item.jd.com") {
			t.Error("unexpected request")
		}
		forwarded = true
		io.WriteString(w, `{"code":200}`)
	}))
	defer server.Close()
	a := App{store: db, pushURL: server.URL, pushToken: "test-fixture"}
	var notice Notice
	db.update(func(s *State) error { notice = s.notice(s.Watches[0], "已补货"); return nil })
	a.notify(notice)
	if !forwarded || db.read().Events[0].Delivery != "推送已受理" {
		t.Fatal("delivery failed")
	}
}
func TestPlatformIsolation(t *testing.T) {
	db, _ := setup(t)
	app := App{store: db, browser: newBrowser("http://unused")}
	var input = sample()
	input.URL = "https://mobile.yangkeduo.com/goods.html?goods_id=1"
	if e := app.change(command{Action: "save", Input: input}); e != nil {
		t.Fatal(e)
	}
	db.update(func(s *State) error {
		s.Accounts["jd"] = Account{Status: "ready"}
		s.Accounts["pdd"] = Account{Status: "ready"}
		s.record(s.Watches[0], Result{"verify", ""}, time.Now().Unix())
		return nil
	})
	st := db.read()
	if st.due(time.Now().Unix()).Site != "pdd" {
		t.Fatal("blocked unrelated platform")
	}
}
