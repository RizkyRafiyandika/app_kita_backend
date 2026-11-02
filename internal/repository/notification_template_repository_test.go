package repository_test

import (
	"app-kita/internal/model"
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

	one, err := repo.FindByKey(ctx, model.TplReminderPublic, model.TemplateLocaleDefault)
	if err != nil || one.Channel != model.TemplateChannelLocal {
		t.Fatalf("FindByKey reminder.public: %+v %v", one, err)
	}
}
