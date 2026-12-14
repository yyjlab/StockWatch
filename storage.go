package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

type platform struct{ Name, Home string }

var sites = map[string]platform{
	"jd":  {"京东", "https://www.jd.com/"},
	"tb":  {"淘宝 / 天猫", "https://www.taobao.com/"},
	"pdd": {"拼多多", "https://mobile.yangkeduo.com/personal.html"},
	"dy":  {"抖音商城", "https://www.douyin.com/"},
}

type route struct{ site, path, key string }

var routes = map[string]route{
	"item.jd.com":             {"jd", "", ""},
	"item.m.jd.com":           {"jd", "/product/", ""},
	"item.taobao.com":         {"tb", "/item.htm", "id"},
	"detail.tmall.com":        {"tb", "/item.htm", "id"},
	"detail.m.tmall.com":      {"tb", "/item.htm", "id"},
	"h5.m.taobao.com":         {"tb", "/awp/core/detail.htm", "id"},
	"mobile.yangkeduo.com":    {"pdd", "/goods.html", "goods_id"},
	"mobile.pinduoduo.com":    {"pdd", "/goods.html", "goods_id"},
	"haohuo.jinritemai.com":   {"dy", "/views/product/item2", "id"},
	"haohuo.m.jinritemai.com": {"dy", "/views/product/item2", "id"},
	"www.douyin.com":          {"dy", "/shop/product/", ""},
	"mall.douyin.com":         {"dy", "/product/detail", "id"},
}
var digits = regexp.MustCompile("^[0-9]{1,30}$")
var jditem = regexp.MustCompile("^/([0-9]{1,30})[.]html$")
var badURL = errors.New("请粘贴打开商品后的 HTTPS 详情页完整链接，暂不支持短链、口令或店铺首页")

// Keep only identity fields. Share links can carry user identifiers.
func product(raw string) (site, link string, err error) {
	u, e := url.Parse(strings.TrimSpace(raw))
	if e != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.RawPath != "" {
		return "", "", badURL
	}
	host := strings.ToLower(u.Host)
	r, ok := routes[host]
	if !ok {
		return "", "", badURL
	}
	q := url.Values{}
	if r.site == "jd" {
		path := u.Path
		if host == "item.m.jd.com" {
			path = strings.TrimPrefix(path, "/product")
		}
		m := jditem.FindStringSubmatch(path)
		if m == nil {
			return "", "", badURL
		}
		return "jd", "https://item.jd.com/" + m[1] + ".html", nil
	}
	if r.key == "" {
		if !strings.HasPrefix(u.Path, r.path) || !digits.MatchString(strings.TrimPrefix(u.Path, r.path)) {
			return "", "", badURL
		}
	} else {
		if u.Path != r.path || !digits.MatchString(u.Query().Get(r.key)) {
			return "", "", badURL
		}
		q.Set(r.key, u.Query().Get(r.key))
	}
	for _, key := range []string{"skuId", "sku_id", "skuID"} {
		if v := u.Query().Get(key); digits.MatchString(v) {
			q.Set(key, v)
		}
	}
	clean := url.URL{Scheme: "https", Host: host, Path: u.Path, RawQuery: q.Encode()}
	return r.site, clean.String(), nil
}

type Input struct {
	Name, URL, Spec, Area string
	Minutes               int
}
type Watch struct {
	Input
	ID                              int64
	Site, Status, Detail, LastKnown string
	Paused                          bool
	Checked, Due                    int64
	Failures                        int
}
type Account struct {
	Status string
	Target int64
}
type Notice struct {
	ID                         int64
	Site, Text, Link, Delivery string
	At                         int64
}
type State struct {
	Watches  []Watch
	Accounts map[string]Account
	Events   []Notice
	Seq      int64
}
type Store struct {
	mu    sync.Mutex
	db    *sql.DB
	state State
}

func openStore(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	db, e := sql.Open("sqlite", path)
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, state: State{Watches: []Watch{}, Accounts: map[string]Account{}, Events: []Notice{}}}
	for code := range sites {
		s.state.Accounts[code] = Account{Status: "pending"}
	}
	// A small personal watchlist and its transition log form one atomic snapshot.
	if _, e = db.Exec("CREATE TABLE IF NOT EXISTS snapshot (id INTEGER PRIMARY KEY, body BLOB NOT NULL)"); e != nil {
		db.Close()
		return nil, e
	}
	var buf []byte
	e = db.QueryRow("SELECT body FROM snapshot WHERE id=1").Scan(&buf)
	if e == nil {
		e = json.Unmarshal(buf, &s.state)
	} else if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	if e != nil {
		db.Close()
		return nil, e
	}
	return s, nil
}
func (s *Store) read() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}
func (s *Store) update(f func(*State) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.state
	next.Accounts = map[string]Account{}
	for k, v := range s.state.Accounts {
		next.Accounts[k] = v
	}
	next.Watches = slices.Clone(s.state.Watches)
	next.Events = slices.Clone(s.state.Events)
	if e := f(&next); e != nil {
		return e
	}
	b, e := json.Marshal(next)
	if e != nil {
		return e
	}
	if _, e = s.db.Exec("INSERT OR REPLACE INTO snapshot(id,body) VALUES (1,?)", b); e != nil {
		return errors.New("数据未保存，请检查存储空间")
	}
	s.state = next
	return nil
}
func (s *State) find(id int64) *Watch {
	for i := range s.Watches {
		if s.Watches[i].ID == id {
			return &s.Watches[i]
		}
	}
	return nil
}
func (s *State) save(id int64, in Input) error {
	site, link, e := product(in.URL)
	if e != nil {
		return e
	}
	in.URL = link
	in.Name = strings.TrimSpace(in.Name)
	in.Spec = strings.TrimSpace(in.Spec)
	in.Area = strings.TrimSpace(in.Area)
	if in.Name == "" || in.Spec == "" || utf8.RuneCountInString(in.Name) > 70 || utf8.RuneCountInString(in.Spec) > 90 || utf8.RuneCountInString(in.Area) > 30 || strings.ContainsAny(in.Name+in.Spec+in.Area, "\r\n<>") {
		return errors.New("请填写商品名和页面上的目标规格")
	}
	if !slices.Contains([]int{5, 10, 20, 30, 60, 120, 360}, in.Minutes) {
		return errors.New("请选择有效的检查间隔")
	}
	for _, w := range s.Watches {
		if w.ID != id && w.URL == link && w.Spec == in.Spec && w.Area == in.Area {
			return errors.New("这个规格已经在监控中")
		}
	}
	if id == 0 {
		s.Seq++
		id = s.Seq
		s.Watches = append(s.Watches, Watch{ID: id})
	}
	w := s.find(id)
	if w == nil {
		return errors.New("商品已移除")
	}
	if w.URL != in.URL || w.Spec != in.Spec || w.Area != in.Area {
		*w = Watch{ID: id, Site: site, Status: "waiting", Paused: w.Paused}
	}
	w.Input = in
	w.Due = 0
	return nil
}
func (s *State) notice(w Watch, message string) Notice {
	s.Seq++
	n := Notice{ID: s.Seq, Site: w.Site, Text: message, Link: w.URL, At: time.Now().Unix(), Delivery: "站内"}
	s.Events = append([]Notice{n}, s.Events...)
	if len(s.Events) > 150 {
		s.Events = s.Events[:150]
	}
	return n
}

type Result struct{ Status, Detail string }

func (s *State) record(old Watch, res Result, now int64) (n Notice) {
	w := s.find(old.ID)
	if w == nil || w.Paused || w.Input != old.Input || s.Accounts[w.Site].Status != "ready" {
		return
	}
	w.Status = res.Status
	w.Detail = res.Detail
	w.Checked = now
	w.Due = now + int64(w.Minutes*60)
	switch res.Status {
	case "verify":
		s.Accounts[w.Site] = Account{Status: "verify", Target: w.ID}
		n = s.notice(*w, sites[w.Site].Name+" 需要登录或验证，已暂停该平台的检查")
	case "available", "soldout":
		w.Failures = 0
		if res.Status == "available" && w.LastKnown == "soldout" {
			n = s.notice(*w, fmt.Sprintf("%s · %s · %s 已补货", sites[w.Site].Name, w.Name, w.Spec))
		}
		w.LastKnown = res.Status
	default:
		w.Status = "unknown"
		w.Failures++
		w.Due = now + int64(w.Minutes*60)*(1<<min(3, w.Failures-1))
		if w.Failures == 3 {
			n = s.notice(*w, w.Name+" 连续三次无法确认库存，请校对商品页")
		}
	}
	return
}
func (s *State) due(now int64) *Watch {
	var first *Watch
	for i := range s.Watches {
		w := &s.Watches[i]
		if w.Paused || s.Accounts[w.Site].Status != "ready" || w.Due > now {
			continue
		}
		if first == nil || w.Due < first.Due {
			first = w
		}
	}
	return first
}
