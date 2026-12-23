package observability

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
)

type metric struct {
	name   string
	help   string
	kind   string
	labels map[string]string
	value  float64
}

type Registry struct {
	mu      sync.RWMutex
	metrics map[string]*metric
}

func NewRegistry() *Registry { return &Registry{metrics: map[string]*metric{}} }

func metricKey(name string, labels map[string]string) string {
	if len(labels) == 0 {
		return name
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(name)
	for _, k := range keys {
		b.WriteByte(0)
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(labels[k])
	}
	return b.String()
}

func cloneLabels(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (r *Registry) AddCounter(name, help string, labels map[string]string, delta float64) {
	if r == nil || delta < 0 {
		return
	}
	key := metricKey(name, labels)
	r.mu.Lock()
	defer r.mu.Unlock()
	item := r.metrics[key]
	if item == nil {
		item = &metric{name: name, help: help, kind: "counter", labels: cloneLabels(labels)}
		r.metrics[key] = item
	}
	item.value += delta
}

func (r *Registry) SetGauge(name, help string, labels map[string]string, value float64) {
	if r == nil {
		return
	}
	key := metricKey(name, labels)
	r.mu.Lock()
	defer r.mu.Unlock()
	item := r.metrics[key]
	if item == nil {
		item = &metric{name: name, help: help, kind: "gauge", labels: cloneLabels(labels)}
		r.metrics[key] = item
	}
	item.value = value
}

func (r *Registry) Observe(name, help string, labels map[string]string, value float64) {
	r.AddCounter(name+"_count", help+" count", labels, 1)
	r.AddCounter(name+"_sum", help+" sum", labels, value)
}

func escapeLabel(value string) string {
	value = strings.ReplaceAll(value, "\\", "\\\\")
	value = strings.ReplaceAll(value, "\n", "\\n")
	value = strings.ReplaceAll(value, "\"", "\\\"")
	return value
}

func (r *Registry) Prometheus() []byte {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	items := make([]metric, 0, len(r.metrics))
	for _, item := range r.metrics {
		copy := *item
		copy.labels = cloneLabels(item.labels)
		items = append(items, copy)
	}
	r.mu.RUnlock()
	sort.Slice(items, func(i, j int) bool {
		if items[i].name == items[j].name {
			return metricKey(items[i].name, items[i].labels) < metricKey(items[j].name, items[j].labels)
		}
		return items[i].name < items[j].name
	})
	var b bytes.Buffer
	described := map[string]bool{}
	for _, item := range items {
		if !described[item.name] {
			if item.help != "" {
				fmt.Fprintf(&b, "# HELP %s %s\n", item.name, strings.ReplaceAll(item.help, "\n", " "))
			}
			fmt.Fprintf(&b, "# TYPE %s %s\n", item.name, item.kind)
			described[item.name] = true
		}
		b.WriteString(item.name)
		if len(item.labels) > 0 {
			keys := make([]string, 0, len(item.labels))
			for k := range item.labels {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			b.WriteByte('{')
			for i, k := range keys {
				if i > 0 {
					b.WriteByte(',')
				}
				fmt.Fprintf(&b, "%s=\"%s\"", k, escapeLabel(item.labels[k]))
			}
			b.WriteByte('}')
		}
		b.WriteByte(' ')
		b.WriteString(strconv.FormatFloat(item.value, 'g', -1, 64))
		b.WriteByte('\n')
	}
	return b.Bytes()
}

func (r *Registry) Snapshot() map[string]float64 {
	out := map[string]float64{}
	if r == nil {
		return out
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for key, item := range r.metrics {
		out[key] = item.value
	}
	return out
}

func (r *Registry) SeriesCount() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.metrics)
}
