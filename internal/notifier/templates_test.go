package notifier

import (
	"app-kita/internal/model"
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestFill_PlaceholderSpacingAndCapital(t *testing.T) {
	cases := []struct {
		name, text string
		vars       Vars
		want       string
	}{
		{"isi biasa", "{{patient_name}} belum menandai obat {{local_label}}", Vars{"patient_name": "Ibu", "local_label": "07:00"},
			"Ibu belum menandai obat 07:00"},
		// Nama cadangan di awal kalimat dikapitalkan.
		{"kapital", "{{patient_name}} belum menandai obat", Vars{"patient_name": "keluarga kamu"},
			"Keluarga kamu belum menandai obat"},
		// Variabel hilang -> kosong, spasi ganda & spasi sebelum tanda baca dirapikan.
		{"variabel hilang", "Jadwal {{time}} masih menunggu .", Vars{}, "Jadwal masih menunggu."},
		{"spasi di placeholder", "Halo {{ observer_name }}!", Vars{"observer_name": "Budi"}, "Halo Budi!"},
		{"tanpa placeholder", "Usulan diterima", nil, "Usulan diterima"},
	}
	for _, tc := range cases {
		if got := fill(tc.text, tc.vars); got != tc.want {
			t.Errorf("%s: fill = %q, mau %q", tc.name, got, tc.want)
		}
	}
}

// Tanpa DB (unit test, sebelum UseTemplateSource) teks diambil dari fallback.
func TestRenderForPriority_UrgentVariant(t *testing.T) {
	ctx := context.Background()
	vars := Vars{"patient_name": "Ibu", "item_label": "obat", "local_label": "07:00"}

	urgent := RenderForPriority(ctx, model.TplDoseMissed, model.PriorityUrgent, vars)
	if !strings.HasPrefix(urgent.Title, "Penting: Ibu") {
		t.Fatalf("URGENT harus memakai dose.missed.urgent: %q", urgent.Title)
	}
	important := RenderForPriority(ctx, model.TplDoseMissed, model.PriorityImportant, vars)
	if important.Title != "Ibu belum menandai obat 07:00" {
		t.Fatalf("IMPORTANT memakai kunci dasar: %q", important.Title)
	}
	// Tidak ada dose.no_report.urgent -> kembali ke kunci dasar, bukan notifikasi kosong.
	noReport := RenderForPriority(ctx, model.TplDoseNoReport, model.PriorityUrgent, vars)
	if noReport.Title != "Ibu: belum ada kabar obat 07:00" || noReport.Body == "" {
		t.Fatalf("varian tidak ada harus jatuh ke kunci dasar: %+v", noReport)
	}
}

type fakeSource struct {
	rows  []model.NotificationTemplate
	err   error
	calls int
}

func (f *fakeSource) ListByChannel(_ context.Context, channel, locale string) ([]model.NotificationTemplate, error) {
	f.calls++
	if channel != model.TemplateChannelPush || locale != model.TemplateLocaleDefault {
		return nil, errors.New("channel/locale salah")
	}
	return f.rows, f.err
}

// Teks dari DB menang atas fallback; cache dimuat ulang paling cepat tiap templateCacheTTL; kunci
// yang hilang dari DB jatuh ke fallback.
func TestStore_DBOverridesFallbackAndCaches(t *testing.T) {
	ctx := context.Background()
	clock := time.Date(2026, 10, 29, 7, 0, 0, 0, time.UTC)
	src := &fakeSource{rows: []model.NotificationTemplate{
		{Key: model.TplLinkClaimed, Title: "Ada yang mau memantau", Body: "{{observer_name}} minta izin."},
	}}
	s := &templateStore{src: src, now: func() time.Time { return clock }}

	if got := s.lookup(ctx, model.TplLinkClaimed); got.Title != "Ada yang mau memantau" {
		t.Fatalf("DB harus menang: %+v", got)
	}
	if src.calls != 1 {
		t.Fatalf("dua lookup dalam TTL harus satu query, dapat %d", src.calls)
	}

	clock = clock.Add(templateCacheTTL)
	src.rows = nil
	src.err = errors.New("db mati")
	if got := s.lookup(ctx, model.TplLinkClaimed); got.Title != "Ada yang mau memantau" {
		t.Fatalf("DB gagal dibaca: cache lama tetap dipakai, dapat %+v", got)
	}
	if src.calls != 2 {
		t.Fatalf("lewat TTL harus memuat ulang, dapat %d query", src.calls)
	}
}

// Fallback harus sama persis dengan seed migrasi 00021 + 00024, supaya baris yang terhapus dari DB tidak
// mengubah teks yang diterima pengguna.
func TestFallback_MatchesMigrationSeed(t *testing.T) {
	var sql string
	for _, f := range []string{"00021_create_notification_templates.sql", "00024_create_device_transfers.sql", "00031_control_visits.sql", "00033_observer_due_reminders.sql", "00034_observer_offline_mute.sql", "00035_device_transferred_empty_template.sql", "00036_backup_vault_and_recovery.sql"} {
		raw, err := os.ReadFile("../../migrations/" + f)
		if err != nil {
			t.Fatalf("baca migrasi: %v", err)
		}
		sql += string(raw)
	}
	// ('key', 'channel', 'audience', 'title', 'body', ...: '' di SQL = satu tanda kutip.
	row := regexp.MustCompile(`\('([a-z_.]+)', '(push|local)', '(patient|observer)',\s*'((?:[^']|'')*)',\s*'((?:[^']|'')*)',`)
	unquote := func(v string) string { return strings.ReplaceAll(v, "''", "'") }
	seeded := map[string]bool{}
	for _, m := range row.FindAllStringSubmatch(sql, -1) {
		key := m[1]
		seeded[key] = true
		fb, ok := fallbackTemplates[key]
		if !ok {
			t.Errorf("%s ada di seed tapi tidak ada di fallbackTemplates", key)
			continue
		}
		if fb.Channel != m[2] || fb.Audience != m[3] || fb.Title != unquote(m[4]) || fb.Body != unquote(m[5]) {
			t.Errorf("%s beda dengan seed:\n fallback %q / %q (%s, %s)\n seed     %q / %q (%s, %s)",
				key, fb.Title, fb.Body, fb.Channel, fb.Audience, unquote(m[4]), unquote(m[5]), m[2], m[3])
		}
	}
	if len(seeded) == 0 {
		t.Fatal("tidak ada baris seed yang terbaca; pola regex perlu dicek")
	}
	for key := range fallbackTemplates {
		if !seeded[key] {
			t.Errorf("%s ada di fallbackTemplates tapi tidak di seed migrasi", key)
		}
	}

	// Cek metadata dialog dari migrasi 00029 + 00031 juga cocok dengan fallbackTemplates.
	metaSQL, err := os.ReadFile("../../migrations/00029_add_template_dialog_metadata.sql")
	if err != nil {
		t.Fatalf("baca migrasi 00029: %v", err)
	}
	upSQL := strings.Split(string(metaSQL), "-- +goose Down")[0]
	upd := regexp.MustCompile(`UPDATE notification_templates\s+SET\s+dialog_mode\s*=\s*'([^']*)',\s+dialog_badge\s*=\s*'([^']*)',\s+dialog_tone\s*=\s*'([^']*)',\s+dialog_icon\s*=\s*'([^']*)',\s+dialog_action\s*=\s*(NULL|'[^']*')\s+WHERE key = '([a-z_.]+)'`)
	dialogSeeded := map[string]bool{}
	checkMeta := func(key, mode, badge, tone, icon, rawAction string) {
		dialogSeeded[key] = true
		fb, ok := fallbackTemplates[key]
		if !ok {
			t.Errorf("%s ada di seed dialog tapi tidak di fallbackTemplates", key)
			return
		}
		wantAction := ""
		if rawAction != "NULL" {
			wantAction = strings.Trim(rawAction, "'")
		}
		if deref(fb.DialogMode) != mode || deref(fb.DialogBadge) != badge ||
			deref(fb.DialogTone) != tone || deref(fb.DialogIcon) != icon || deref(fb.DialogAction) != wantAction {
			t.Errorf("%s dialog metadata beda antara migrasi dan fallback", key)
		}
	}
	for _, m := range upd.FindAllStringSubmatch(upSQL, -1) {
		checkMeta(m[6], m[1], m[2], m[3], m[4], m[5])
	}
	insMeta := regexp.MustCompile(`\('([a-z_.]+)', '(?:push|local)', '(?:patient|observer)',\s*'(?:[^']|'')*',\s*'(?:[^']|'')*',\s*'([^']*)',\s*'([^']*)',\s*'([^']*)',\s*'([^']*)',\s*(NULL|'[^']*')\)`)
	for _, f := range []string{"00031_control_visits.sql", "00033_observer_due_reminders.sql", "00034_observer_offline_mute.sql", "00035_device_transferred_empty_template.sql", "00036_backup_vault_and_recovery.sql"} {
		extraSQL, err := os.ReadFile("../../migrations/" + f)
		if err != nil {
			t.Fatalf("baca migrasi %s: %v", f, err)
		}
		extraUp := strings.Split(string(extraSQL), "-- +goose Down")[0]
		for _, m := range insMeta.FindAllStringSubmatch(extraUp, -1) {
			checkMeta(m[1], m[2], m[3], m[4], m[5], m[6])
		}
	}
	if len(dialogSeeded) == 0 {
		t.Fatal("tidak ada metadata dialog yang terbaca dari migrasi")
	}
	for key, fb := range fallbackTemplates {
		if deref(fb.DialogMode) != "" && !dialogSeeded[key] {
			t.Errorf("%s punya DialogMode di fallback tapi tidak di migrasi", key)
		}
	}
}
