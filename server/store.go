package main

import (
	"sort"
	"sync"
	"time"
)

// AlertState 是单个告警（按 fingerprint 去重）的当前状态。
type AlertState struct {
	Fingerprint  string            `json:"fingerprint"`
	Status       string            `json:"status"`
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations"`
	StartsAt     time.Time         `json:"startsAt"`
	EndsAt       time.Time         `json:"endsAt"`
	GeneratorURL string            `json:"generatorURL"`
	UpdatedAt    time.Time         `json:"updatedAt"`
}

func (a AlertState) AlertName() string { return a.Labels["alertname"] }

func (a AlertState) Summary() string {
	if s := a.Annotations["summary"]; s != "" {
		return s
	}
	return a.Annotations["description"]
}

type NotificationAlert struct {
	Status      string            `json:"status"`
	Fingerprint string            `json:"fingerprint"`
	Labels      map[string]string `json:"labels"`
	Summary     string            `json:"summary"`
}

// Notification 记录一次 webhook 推送（一个告警组的一条通知）。
type Notification struct {
	ReceivedAt      time.Time           `json:"receivedAt"`
	Status          string              `json:"status"`
	Receiver        string              `json:"receiver"`
	GroupKey        string              `json:"groupKey"`
	GroupLabels     map[string]string   `json:"groupLabels"`
	TruncatedAlerts uint64              `json:"truncatedAlerts"`
	Alerts          []NotificationAlert `json:"alerts"`
}

type ApplyResult struct {
	ReceivedAt time.Time
	Firing     int
	Resolved   int
}

type Snapshot struct {
	StartedAt          time.Time
	Now                time.Time
	TotalNotifications int
	FiringTotal        int
	ResolvedTotal      int
	LastReceivedAt     time.Time
	Firing             []AlertState
	Resolved           []AlertState
	Notifications      []Notification
}

const maxResolvedAlerts = 100

type Store struct {
	mu            sync.Mutex
	alerts        map[string]*AlertState
	notifications []Notification
	historyLimit  int

	startedAt          time.Time
	lastReceivedAt     time.Time
	totalNotifications int
	firingTotal        int
	resolvedTotal      int
}

func NewStore(historyLimit int) *Store {
	if historyLimit <= 0 {
		historyLimit = 200
	}
	return &Store{
		alerts:       make(map[string]*AlertState),
		historyLimit: historyLimit,
		startedAt:    time.Now(),
	}
}

// Apply 吸收一条通知：更新告警状态表，并把通知记入历史（最新的在最前）。
func (s *Store) Apply(msg *WebhookMessage) ApplyResult {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	res := ApplyResult{ReceivedAt: now}

	note := Notification{
		ReceivedAt:      now,
		Status:          msg.Status,
		Receiver:        msg.Receiver,
		GroupKey:        msg.GroupKey,
		GroupLabels:     msg.GroupLabels,
		TruncatedAlerts: msg.TruncatedAlerts,
	}

	for _, a := range msg.Alerts {
		state, ok := s.alerts[a.Fingerprint]
		if !ok {
			state = &AlertState{Fingerprint: a.Fingerprint}
			s.alerts[a.Fingerprint] = state
		}
		prevStatus := state.Status

		state.Status = a.Status
		state.Labels = a.Labels
		state.Annotations = a.Annotations
		state.StartsAt = a.StartsAt
		state.EndsAt = a.EndsAt
		state.GeneratorURL = a.GeneratorURL
		state.UpdatedAt = now

		switch a.Status {
		case statusFiring:
			if prevStatus != statusFiring {
				s.firingTotal++
				res.Firing++
			}
		case statusResolved:
			if prevStatus != statusResolved {
				s.resolvedTotal++
				res.Resolved++
			}
		}

		note.Alerts = append(note.Alerts, NotificationAlert{
			Status:      a.Status,
			Fingerprint: a.Fingerprint,
			Labels:      a.Labels,
			Summary:     a.Annotations["summary"],
		})
	}

	s.notifications = append([]Notification{note}, s.notifications...)
	if len(s.notifications) > s.historyLimit {
		s.notifications = s.notifications[:s.historyLimit]
	}
	s.totalNotifications++
	s.lastReceivedAt = now
	s.pruneResolvedLocked()

	return res
}

// pruneResolvedLocked 避免长期运行后已恢复告警无限累积。
func (s *Store) pruneResolvedLocked() {
	var resolved []*AlertState
	for _, st := range s.alerts {
		if st.Status == statusResolved {
			resolved = append(resolved, st)
		}
	}
	if len(resolved) <= maxResolvedAlerts {
		return
	}
	sort.Slice(resolved, func(i, j int) bool { return resolved[i].UpdatedAt.After(resolved[j].UpdatedAt) })
	for _, st := range resolved[maxResolvedAlerts:] {
		delete(s.alerts, st.Fingerprint)
	}
}

func (s *Store) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	snap := Snapshot{
		StartedAt:          s.startedAt,
		Now:                time.Now(),
		TotalNotifications: s.totalNotifications,
		FiringTotal:        s.firingTotal,
		ResolvedTotal:      s.resolvedTotal,
		LastReceivedAt:     s.lastReceivedAt,
		Firing:             []AlertState{},
		Resolved:           []AlertState{},
		Notifications:      append([]Notification{}, s.notifications...),
	}

	for _, st := range s.alerts {
		switch st.Status {
		case statusFiring:
			snap.Firing = append(snap.Firing, *st)
		default:
			snap.Resolved = append(snap.Resolved, *st)
		}
	}

	sort.Slice(snap.Firing, func(i, j int) bool {
		if snap.Firing[i].AlertName() != snap.Firing[j].AlertName() {
			return snap.Firing[i].AlertName() < snap.Firing[j].AlertName()
		}
		return formatLabels(snap.Firing[i].Labels) < formatLabels(snap.Firing[j].Labels)
	})
	sort.Slice(snap.Resolved, func(i, j int) bool {
		return snap.Resolved[i].UpdatedAt.After(snap.Resolved[j].UpdatedAt)
	})

	return snap
}
