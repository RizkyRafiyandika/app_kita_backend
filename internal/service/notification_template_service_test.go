package service_test

import (
	"app-kita/internal/model"
	"app-kita/internal/service"
	"context"
	"errors"
	"testing"
	"time"
)

type fakeTemplateRepo struct{ channel string }

func (f *fakeTemplateRepo) FindByKey(context.Context, string, string) (*model.NotificationTemplate, error) {
	return nil, errors.New("tidak dipakai")
}

func (f *fakeTemplateRepo) ListByChannel(_ context.Context, channel, _ string) ([]model.NotificationTemplate, error) {
	f.channel = channel
	return []model.NotificationTemplate{{Key: model.TplReminderDose, Title: "t", Body: "b", UpdatedAt: time.Unix(0, 0)}}, nil
}

func TestNotificationTemplates_ChannelValidated(t *testing.T) {
	repo := &fakeTemplateRepo{}
	svc := service.NewNotificationTemplateService(repo)

	for _, bad := range []string{"", "email", "LOCAL"} {
		if _, err := svc.List(context.Background(), bad); !errors.Is(err, service.ErrValidation) {
			t.Fatalf("channel %q harus ditolak, dapat %v", bad, err)
		}
	}
	items, err := svc.List(context.Background(), model.TemplateChannelLocal)
	if err != nil || len(items) != 1 || items[0].Key != model.TplReminderDose || repo.channel != "local" {
		t.Fatalf("channel local: items=%+v err=%v channel=%s", items, err, repo.channel)
	}
}
