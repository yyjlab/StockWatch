package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

//go:embed web/index.html web/style.css dist/app.js
var assets embed.FS

const lease = 10 * time.Minute

type Manual struct {
	Site          string
	Until, Target int64
	key           string
	ctx           context.Context
	stop          context.CancelFunc
}
type App struct {
	store               *Store
	browser             *Browser
	proxy               http.Handler
	control             sync.Mutex
	session             *Manual
	busy                atomic.Bool
	pushToken, password string
	pushURL             string
}

func (a *App) active() *Manual {
	a.control.Lock()
	defer a.control.Unlock()
	if a.session != nil && a.session.ctx.Err() != nil {
		a.session = nil
	}
	return a.session
}
func (a *App) claim() bool { return a.busy.CompareAndSwap(false, true) }
func (a *App) release()    { a.busy.Store(false) }
func respond(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, e error) {
	w.WriteHeader(400)
	respond(w, map[string]string{"error": e.Error()})
}
func (a *App) notify(n Notice) {
	if n.ID == 0 || a.pushToken == "" {
		return
	}
	status := "推送失败"
	if a.send(n.Text, n.Link) == nil {
		status = "推送已受理"
	}
	if err := a.store.update(func(s *State) error {
		for i := range s.Events {
			if s.Events[i].ID == n.ID {
				s.Events[i].Delivery = status
				break
			}
		}
		return nil
	}); err != nil {
		log.Print(err)
	}
}
func (a *App) send(title, link string) error {
	if a.pushToken == "" {
		return errors.New("未设置 PUSHPLUS_TOKEN")
	}
	data, _ := json.Marshal(map[string]string{"token": a.pushToken, "title": "StockWatch · " + title, "content": title + "\n" + link, "template": "txt"})
	client := http.Client{Timeout: 9 * time.Second, CheckRedirect: noRedirect}
	errPush := errors.New("推送未被受理，请检查网络与 PushPlus 配置")
	r, e := client.Post(a.pushURL, "application/json", bytes.NewReader(data))
	if e != nil {
		return errPush
	}
	defer r.Body.Close()
	var reply struct{ Code int }
	if r.StatusCode != 200 || json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&reply) != nil || reply.Code != 200 {
		return errPush
	}
	return nil
}
func (a *App) tick(ctx context.Context) {
	if !a.claim() {
		return
	}
	defer a.release()
	if a.active() != nil {
		return
	}
	state := a.store.read()
	w := state.due(time.Now().Unix())
	if w == nil {
		return
	}
	result := a.browser.check(ctx, *w)
	if ctx.Err() != nil {
		return
	}
	var event Notice
	e := a.store.update(func(s *State) error { event = s.record(*w, result, time.Now().Unix()); return nil })
	if e != nil {
		log.Print(e)
		return
	}
	a.notify(event)
}
func (a *App) run(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	// Check the local WebDriver session without reloading any shopping page.
	heartbeat := time.NewTicker(4 * time.Minute)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			if a.claim() {
				if a.browser.session != "" && a.active() == nil {
					ping, cancel := context.WithTimeout(ctx, 5*time.Second)
					a.browser.request(ping, "GET", a.browser.session+"/window", nil, nil)
					cancel()
				}
				a.release()
			}
		case <-tick.C:
			a.tick(ctx)
		}
	}
}

type command struct {
	Input
	Action, Site string
	ID           int64
}

func (a *App) change(c command) error {
	return a.store.update(func(s *State) error {
		if c.Action == "save" {
			return s.save(c.ID, c.Input)
		}
		if c.Action == "disable" {
			if _, ok := sites[c.Site]; !ok {
				return errors.New("未知平台")
			}
			s.Accounts[c.Site] = Account{Status: "pending"}
			return nil
		}
		w := s.find(c.ID)
		if w == nil {
			return errors.New("未找到商品")
		}
		switch c.Action {
		case "remove":
			for i, item := range s.Watches {
				if item.ID == c.ID {
					s.Watches = append(s.Watches[:i], s.Watches[i+1:]...)
					break
				}
			}
		case "pause":
			w.Paused = true
		case "resume":
			w.Paused = false
			w.Due = 0
		case "check":
			if w.Paused || s.Accounts[w.Site].Status != "ready" {
				return errors.New("请先登录并恢复该商品监控")
			}
			if time.Now().Unix()-w.Checked < 60 {
				return errors.New("刚刚检查过，请稍后再试")
			}
			w.Due = 0
		default:
			return errors.New("未知操作")
		}
		return nil
	})
}
func owns(r *http.Request, m *Manual) bool {
	c, e := r.Cookie("watch-control")
	return m != nil && e == nil && c.Value == m.key
}
func (a *App) login(w http.ResponseWriter, r *http.Request, c command) error {
	if !a.claim() {
		return errors.New("浏览器正在检查商品，请稍后重试")
	}
	defer a.release()
	m := a.active()
	if c.Action == "open" {
		if m != nil {
			return errors.New("请先结束当前登录窗口")
		}
		p, ok := sites[c.Site]
		if !ok {
			return errors.New("未知平台")
		}
		state := a.store.read()
		ac := state.Accounts[c.Site]
		target := c.ID
		if target == 0 && ac.Status == "verify" {
			target = ac.Target
		}
		link := p.Home
		if item := state.find(target); item != nil && item.Site == c.Site {
			link = item.URL
		} else {
			target = 0
		}
		if e := a.browser.navigate(r.Context(), link, ac.Status == "verify" && target != 0); e != nil {
			return e
		}
		key := make([]byte, 24)
		if _, e := rand.Read(key); e != nil {
			return e
		}
		ctx, stop := context.WithTimeout(context.Background(), lease)
		m = &Manual{Site: c.Site, Target: target, Until: time.Now().Add(lease).Unix(), key: hex.EncodeToString(key), ctx: ctx, stop: stop}
		a.control.Lock()
		a.session = m
		a.control.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "watch-control", Value: m.key, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: int(lease.Seconds())})
		return nil
	}
	if !owns(r, m) {
		return errors.New("登录窗口已过期，请重新打开")
	}
	if c.Action == "confirm" {
		result, e := a.browser.probe(r.Context(), Watch{Site: m.Site}, true)
		if e != nil {
			return e
		}
		if result.Status != "ready" {
			return errors.New("请在官方页面完成登录或验证，再点击确认")
		}
		e = a.store.update(func(s *State) error {
			s.Accounts[m.Site] = Account{Status: "ready"}
			for i := range s.Watches {
				row := &s.Watches[i]
				if row.Site == m.Site && (row.Status == "verify" || row.ID == m.Target || row.Status == "unknown") {
					row.Due = 0
					row.Status = "waiting"
					row.Detail = ""
				}
			}
			return nil
		})
		if e != nil {
			return e
		}
	}
	m.stop()
	http.SetCookie(w, &http.Cookie{Name: "watch-control", Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	return nil
}
func (a *App) remote(w http.ResponseWriter, r *http.Request) {
	m := a.active()
	if r.Method != "GET" || !owns(r, m) {
		http.Error(w, "登录窗口已关闭", 403)
		return
	}
	if r.Header.Get("Upgrade") != "" && r.Header.Get("Origin") == "" {
		http.Error(w, "Forbidden", 403)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	unregister := context.AfterFunc(m.ctx, cancel)
	defer unregister()
	r = r.WithContext(ctx)
	r.Header.Del("Cookie")
	r.Header.Del("Authorization")
	a.proxy.ServeHTTP(w, r)
}

// Preview never updates the last known stock or sends a notification.
func (a *App) preview(r *http.Request) (Result, error) {
	if !a.claim() {
		return Result{}, errors.New("浏览器正在读取页面，请稍后再试")
	}
	defer a.release()
	m := a.active()
	if !owns(r, m) || m.Target == 0 {
		return Result{}, errors.New("请从商品的校对窗口读取")
	}
	state := a.store.read()
	watch := state.find(m.Target)
	if watch == nil || watch.Site != m.Site {
		return Result{}, errors.New("监控商品已变更")
	}
	return a.browser.probe(r.Context(), *watch, false)
}

func (a *App) api(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" {
		m := a.active()
		respond(w, struct {
			State
			Manual                 *Manual
			CanControl, Push, Busy bool
		}{a.store.read(), m, owns(r, m), a.pushToken != "", a.busy.Load()})
		return
	}
	if r.Method != "POST" || r.Header.Get("X-StockWatch") != "1" {
		http.Error(w, "Forbidden", 403)
		return
	}
	var c command
	if e := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&c); e != nil {
		fail(w, errors.New("提交内容无效"))
		return
	}
	var e error
	switch c.Action {
	case "preview":
		res, err := a.preview(r)
		if err != nil {
			fail(w, err)
			return
		}
		respond(w, res)
		return
	case "open", "confirm", "cancel":
		e = a.login(w, r, c)
	case "test":
		e = a.send("通知测试", "这是一条由你发起的测试消息。")
	default:
		e = a.change(c)
	}
	if e != nil {
		fail(w, e)
		return
	}
	respond(w, map[string]bool{"ok": true})
}
func (a *App) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })
	mux.HandleFunc("/api", a.api)
	mux.HandleFunc("/remote/", a.remote)
	for uri, file := range map[string]string{"/{$}": "web/index.html", "/style.css": "web/style.css", "/app.js": "dist/app.js"} {
		mux.Handle("GET "+uri, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, fs.FS(assets), file) }))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, e := net.SplitHostPort(host); e == nil {
			host = h
		}
		if host != "127.0.0.1" && host != "localhost" && host != "::1" {
			http.Error(w, "仅支持本机或本机端口转发访问", 403)
			return
		}
		if v := r.Header.Get("Origin"); v != "" && v != "http://"+r.Host && v != "https://"+r.Host {
			http.Error(w, "Forbidden", 403)
			return
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "Forbidden", 403)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Cache-Control", "no-store")
		if !strings.HasPrefix(r.URL.Path, "/remote/") {
			w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		}
		if a.password != "" && r.URL.Path != "/healthz" {
			name, pwd, ok := r.BasicAuth()
			if !ok || name != "admin" || subtle.ConstantTimeCompare([]byte(pwd), []byte(a.password)) != 1 {
				w.Header().Set("WWW-Authenticate", `Basic realm="StockWatch"`)
				http.Error(w, "请输入控制台密码", 401)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}
func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
func main() {
	bind := env("LISTEN", "127.0.0.1:8790")
	pass := os.Getenv("STOCKWATCH_PASSWORD")
	if !strings.HasPrefix(bind, "127.0.0.1:") && len(pass) < 12 {
		log.Fatal("请设置至少 12 位控制台密码 STOCKWATCH_PASSWORD")
	}
	store, e := openStore(env("DB_PATH", "data/stockwatch.db"))
	if e != nil {
		log.Fatal(e)
	}
	defer store.db.Close()
	vnc, e := url.Parse(env("NOVNC_URL", "http://127.0.0.1:7900"))
	if e != nil {
		log.Fatal(e)
	}
	proxy := httputil.NewSingleHostReverseProxy(vnc)
	app := &App{store: store, browser: newBrowser(env("DRIVER_URL", "http://127.0.0.1:4444")), proxy: http.StripPrefix("/remote", proxy), pushToken: os.Getenv("PUSHPLUS_TOKEN"), pushURL: "https://www.pushplus.plus/send", password: pass}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := http.Server{Addr: bind, Handler: app.handler(), ReadHeaderTimeout: 7 * time.Second, IdleTimeout: 60 * time.Second}
	done := make(chan struct{})
	go func() { defer close(done); app.run(ctx) }()
	go func() {
		<-ctx.Done()
		if m := app.active(); m != nil {
			m.stop()
		}
		closing, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		server.Shutdown(closing)
	}()
	fmt.Println("StockWatch listening on", bind)
	if e := server.ListenAndServe(); e != nil && !errors.Is(e, http.ErrServerClosed) {
		log.Fatal(e)
	}
	stop()
	<-done
	closing, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server.Shutdown(closing)
	if app.claim() {
		app.browser.close(closing)
	}
}
