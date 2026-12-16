package repository_test

import (
	"app-kita/internal/model"
	"app-kita/internal/notifier"
	"app-kita/internal/repository"
	"context"
	"testing"
)

// Seed migrasi 00021 + 00024 == fallback di kode, per kunci, termasuk channel dan audience.
func TestNotificationTemplates_SeedMatchesFallback(t *testing.T) {
	db := setupTestDB(t)
	repo := repository.NewNotificationTemplateRepository(db)
	ctx := context.Background()

	seeded := map[string]model.NotificationTemplate{}
	for _, ch := range []string{model.TemplateChannelPush, model.TemplateChannelLocal} {
		rows, err := repo.ListByChannel(ctx, ch, model.TemplateLocaleDefault)
		if err != nil {
			t.Fatalf("list %s: %v", ch, err)
		}
		for _, r := range rows {
			seeded[r.Key] = r
		}
	}

	fallback := notifier.FallbackTemplates()
	if len(seeded) != len(fallback) {
		t.Errorf("jumlah seed %d, fallback %d", len(seeded), len(fallback))
	}
	for key, fb := range fallback {
		got, ok := seeded[key]
		if !ok {
			t.Errorf("%s ada di fallback tapi tidak di DB", key)
			continue
		}
		if got.Channel != fb.Channel || got.Audience != fb.Audience || got.Title != fb.Title || got.Body != fb.Body ||
			strVal(got.DialogMode) != strVal(fb.DialogMode) || strVal(got.DialogBadge) != strVal(fb.DialogBadge) ||
			strVal(got.DialogTone) != strVal(fb.DialogTone) || strVal(got.DialogIcon) != strVal(fb.DialogIcon) ||
			strVal(got.DialogAction) != strVal(fb.DialogAction) {
			t.Errorf("%s beda:\n db       %+v\n fallback %+v", key, got, fb)
		}
	}

	one, err := repo.FindByKey(ctx, model.TplReminderPublic, model.TemplateLocaleDefault)
	if err != nil || one.Channel != model.TemplateChannelLocal {
		t.Fatalf("FindByKey reminder.public: %+v %v", one, err)
	}
}

func strVal(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
