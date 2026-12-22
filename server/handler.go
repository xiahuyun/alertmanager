package main

import (
	"encoding/json"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	_ "embed"
)

//go:embed web/index.html
var indexHTML string

var indexTmpl = template.Must(template.New("index").Funcs(template.FuncMap{
	"fmtLabels": formatLabels,
	"fmtTime": func(t time.Time) string {
		if t.IsZero() || t.Year() < 1970 {
			return "-"
		}
		return t.Local().Format("2006-01-02 15:04:05")
	},
	"duration": func(d time.Duration) string {
		return d.Truncate(time.Second).String()
	},
}).Parse(indexHTML))

type Server struct {
	store *Store
	log   *slog.Logger
	mux   *http.ServeMux
}

func NewServer(store *Store, logger *slog.Logger) *Server {
	s := &Server{store: store, log: logger, mux: http.NewServeMux()}
	s.mux.HandleFunc("POST /alerts", s.handleWebhook)
	s.mux.HandleFunc("GET /", s.handleIndex)
	s.mux.HandleFunc("GET /api/state", s.handleState)
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		s.log.Warn("读取请求体失败", "err", err, "remote", r.RemoteAddr)
		http.Error(w, "读取请求体失败", http.StatusBadRequest)
		return
	}

	var msg WebhookMessage
	if err := json.Unmarshal(body, &msg); err != nil {
		s.log.Error("payload 不是合法 JSON", "err", err, "body", truncate(string(body), 512))
		http.Error(w, "payload 不是合法 JSON", http.StatusBadRequest)
		return
	}
	if err := msg.validate(); err != nil {
		s.log.Error("payload 校验失败", "err", err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	res := s.store.Apply(&msg)

	s.log.Info("收到告警通知",
		"status", msg.Status,
		"receiver", msg.Receiver,
		"alerts", len(msg.Alerts),
		"new_firing", res.Firing,
		"new_resolved", res.Resolved,
		"group", formatLabels(msg.GroupLabels),
		"groupKey", msg.GroupKey,
	)
	for _, a := range msg.Alerts {
		s.log.Info("告警明细",
			"status", a.Status,
			"alertname", a.Labels["alertname"],
			"labels", formatLabels(a.Labels),
			"summary", a.Annotations["summary"],
			"startsAt", fmtLogTime(a.StartsAt),
			"endsAt", fmtLogTime(a.EndsAt),
			"fingerprint", a.Fingerprint,
		)
	}

	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	snap := s.store.Snapshot()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := indexTmpl.Execute(w, snap); err != nil {
		s.log.Error("渲染状态页失败", "err", err)
	}
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(s.store.Snapshot()); err != nil {
		s.log.Error("输出状态 JSON 失败", "err", err)
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

func fmtLogTime(t time.Time) string {
	if t.IsZero() || t.Year() < 1970 {
		return "-"
	}
	return t.Local().Format(time.RFC3339)
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
