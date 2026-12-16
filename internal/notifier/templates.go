package notifier

import (
	"app-kita/internal/model"
	"context"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const templateCacheTTL = 60 * time.Second

type Vars map[string]string

type Rendered struct {
	Title        string
	Body         string
	DialogMode   string
	DialogBadge  string
	DialogTone   string
	DialogIcon   string
	DialogAction string
}

// WithTemplateDialog menyalin metadata dialog hasil render DB/fallback ke payload data FCM.
// Jika template tidak menandai dialog_mode, data dikembalikan tanpa flag dialog.
func WithTemplateDialog(msg Rendered, data map[string]string) map[string]string {
	out := make(map[string]string, len(data)+6)
	for k, v := range data {
		out[k] = v
	}
	if msg.DialogMode == "" {
		return out
	}
	out[DataKeyDialog] = "1"
	out[DataKeyDialogMode] = msg.DialogMode
	if msg.DialogBadge != "" {
		out[DataKeyDialogBadge] = msg.DialogBadge
	}
	if msg.DialogTone != "" {
		out[DataKeyDialogTone] = msg.DialogTone
	}
	if msg.DialogIcon != "" {
		out[DataKeyDialogIcon] = msg.DialogIcon
	}
	if msg.DialogAction != "" {
		out[DataKeyDialogAction] = msg.DialogAction
	}
	return out
}

type TemplateSource interface {
	ListByChannel(ctx context.Context, channel, locale string) ([]model.NotificationTemplate, error)
}

type templateStore struct {
	mu       sync.Mutex
	src      TemplateSource
	now      func() time.Time
	cache    map[string]model.NotificationTemplate
	loadedAt time.Time
	warned   map[string]bool
}

var defaultStore = &templateStore{now: time.Now}

func UseTemplateSource(src TemplateSource) {
	defaultStore.mu.Lock()
	defer defaultStore.mu.Unlock()
	defaultStore.src = src
	defaultStore.cache = nil
	defaultStore.loadedAt = time.Time{}
}

func Render(ctx context.Context, key string, vars Vars) Rendered {
	t := defaultStore.lookup(ctx, key)
	return Rendered{
		Title:        fill(t.Title, vars),
		Body:         fill(t.Body, vars),
		DialogMode:   deref(t.DialogMode),
		DialogBadge:  fillOpt(t.DialogBadge, vars),
		DialogTone:   deref(t.DialogTone),
		DialogIcon:   deref(t.DialogIcon),
		DialogAction: fillOpt(t.DialogAction, vars),
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func fillOpt(s *string, vars Vars) string {
	if s == nil || *s == "" {
		return ""
	}
	return fill(*s, vars)
}
func RenderForPriority(ctx context.Context, key, priority string, vars Vars) Rendered {
	if priority == model.PriorityUrgent {
		if urgent := key + model.TemplateUrgentSuffix; defaultStore.has(ctx, urgent) {
			key = urgent
		}
	}
	return Render(ctx, key, vars)
}

func (s *templateStore) has(ctx context.Context, key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked(ctx)
	if _, ok := s.cache[key]; ok {
		return true
	}
	_, ok := fallbackTemplates[key]
	return ok
}

func (s *templateStore) lookup(ctx context.Context, key string) model.NotificationTemplate {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked(ctx)
	if t, ok := s.cache[key]; ok {
		return t
	}
	if s.src != nil && !s.warned[key] {
		if s.warned == nil {
			s.warned = map[string]bool{}
		}
		s.warned[key] = true
		slog.Warn("template notifikasi tidak ada di DB, pakai fallback", "key", key)
	}
	if t, ok := fallbackTemplates[key]; ok {
		return withKey(key, t)
	}
	if !s.warned[key+"#missing"] {
		if s.warned == nil {
			s.warned = map[string]bool{}
		}
		s.warned[key+"#missing"] = true
		slog.Error("template notifikasi tidak dikenal, teks kosong", "key", key)
	}
	return model.NotificationTemplate{}
}

func (s *templateStore) refreshLocked(ctx context.Context) {
	if s.src == nil {
		return
	}
	if s.cache != nil && s.now().Sub(s.loadedAt) < templateCacheTTL {
		return
	}
	rows, err := s.src.ListByChannel(ctx, model.TemplateChannelPush, model.TemplateLocaleDefault)
	s.loadedAt = s.now() // juga saat gagal, supaya DB yang mati tidak dibanjiri query
	if err != nil {
		slog.Error("muat template notifikasi gagal", "err", err)
		return
	}
	cache := make(map[string]model.NotificationTemplate, len(rows))
	for _, r := range rows {
		cache[r.Key] = r
	}
	s.cache = cache
	s.warned = nil
}

var (
	placeholderPattern = regexp.MustCompile(`\{\{\s*([a-z0-9_]+)\s*\}\}`)
	spaceBeforePunct   = regexp.MustCompile(`\s+([.,!?:;)])`)
)

func fill(text string, vars Vars) string {
	out := placeholderPattern.ReplaceAllStringFunc(text, func(m string) string {
		name := placeholderPattern.FindStringSubmatch(m)[1]
		return vars[name]
	})
	out = strings.Join(strings.Fields(out), " ")
	out = spaceBeforePunct.ReplaceAllString(out, "$1")
	return capitalizeFirst(strings.TrimSpace(out))
}

func capitalizeFirst(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError {
		return s
	}
	return string(unicode.ToUpper(r)) + s[size:]
}
