package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Alertmanager webhook payload (version 4).
// 参考 https://prometheus.io/docs/alerting/latest/configuration/#webhook_config
type WebhookMessage struct {
	Version           string            `json:"version"`
	GroupKey          string            `json:"groupKey"`
	TruncatedAlerts   uint64            `json:"truncatedAlerts"`
	Status            string            `json:"status"`
	Receiver          string            `json:"receiver"`
	GroupLabels       map[string]string `json:"groupLabels"`
	CommonLabels      map[string]string `json:"commonLabels"`
	CommonAnnotations map[string]string `json:"commonAnnotations"`
	ExternalURL       string            `json:"externalURL"`
	Alerts            []WebhookAlert    `json:"alerts"`
}

type WebhookAlert struct {
	Status       string            `json:"status"`
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations"`
	StartsAt     time.Time         `json:"startsAt"`
	EndsAt       time.Time         `json:"endsAt"`
	GeneratorURL string            `json:"generatorURL"`
	Fingerprint  string            `json:"fingerprint"`
}

const (
	statusFiring   = "firing"
	statusResolved = "resolved"
)

// validate 只做必要校验：Alertmanager 的推送是外部输入，坏数据应当拒绝并记录。
func (m *WebhookMessage) validate() error {
	if len(m.Alerts) == 0 {
		return fmt.Errorf("payload 中没有 alerts")
	}
	if m.Status != statusFiring && m.Status != statusResolved {
		return fmt.Errorf("非法的顶层 status: %q", m.Status)
	}
	for i := range m.Alerts {
		a := &m.Alerts[i]
		if a.Status != statusFiring && a.Status != statusResolved {
			return fmt.Errorf("alerts[%d] 的 status 非法: %q", i, a.Status)
		}
		if len(a.Labels) == 0 {
			return fmt.Errorf("alerts[%d] 缺少 labels", i)
		}
		if a.Fingerprint == "" {
			a.Fingerprint = fingerprint(a.Labels)
		}
	}
	return nil
}

func fingerprint(labels map[string]string) string {
	sum := sha256.Sum256([]byte(formatLabels(labels)))
	return hex.EncodeToString(sum[:])[:16]
}

// formatLabels 把 labels 输出成稳定的 `a="b", c="d"` 形式，便于日志与页面展示。
func formatLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return "{}"
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%q", k, labels[k]))
	}
	return strings.Join(parts, ", ")
}
