package notifier

import "app-kita/internal/model"

// fallbackTemplates adalah salinan seed migrasi 00021 + 00024. Dipakai kalau sumber DB belum
// dipasang (unit test), gagal dimuat, atau barisnya terhapus, supaya notifikasi tidak pernah
// terkirim kosong. Wajib sama persis dengan seed: dicek TestFallback_MatchesMigrationSeed dan
// TestNotificationTemplates_SeedMatchesFallback. Mengubah teks di DB tetap jalan tanpa deploy;
// fallback hanya jaring pengaman.
var fallbackTemplates = map[string]model.NotificationTemplate{
	model.TplDoseMissed: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudienceObserver,
		Title: "{{patient_name}} belum menandai obat {{local_label}}",
		Body:  "Pengingat {{item_label}} jam {{local_label}} sudah tampil di HP {{patient_name}}, tapi belum ditandai. Mungkin sudah diminum dan lupa menandai."},
	model.TplDoseMissed + model.TemplateUrgentSuffix: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudienceObserver,
		Title: "Penting: {{patient_name}} belum menandai obat {{local_label}}",
		Body:  "{{item_label}} ditandai penting. Pengingatnya sudah tampil tapi belum ditandai, sebaiknya hubungi {{patient_name}} sekarang."},
	model.TplDoseUnreminded: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudienceObserver,
		Title: "{{patient_name}}: pengingat {{local_label}} gagal muncul",
		Body:  "Pengingat {{item_label}} jam {{local_label}} tidak tampil di HP {{patient_name}}. Ini masalah aplikasi atau izin HP, bukan kelalaian. Bantu cek pengaturan notifikasinya."},
	model.TplDoseUnreminded + model.TemplateUrgentSuffix: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudienceObserver,
		Title: "Penting: pengingat {{patient_name}} jam {{local_label}} gagal muncul",
		Body:  "{{item_label}} ditandai penting, tapi pengingatnya tidak tampil di HP {{patient_name}} (masalah aplikasi atau izin, bukan kelalaian). Sebaiknya ingatkan langsung."},
	model.TplDoseNoReport: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudienceObserver,
		Title: "{{patient_name}}: belum ada kabar obat {{local_label}}",
		Body:  "HP {{patient_name}} belum mengirim kabar untuk {{item_label}} jam {{local_label}}. Mungkin sedang offline, kabar menyusul saat tersambung."},
	model.TplDoseLateReportTaken: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudienceObserver,
		Title: "{{patient_name}} sudah menandai obat {{local_label}}",
		Body:  "Kabar susulan: {{item_label}} jam {{local_label}} ditandai sudah diminum."},
	model.TplDoseLateReportSkipped: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudienceObserver,
		Title: "{{patient_name}} melewati obat {{local_label}}",
		Body:  "Kabar susulan: {{item_label}} jam {{local_label}} ditandai dilewati."},
	model.TplDoseLateReportMissed: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudienceObserver,
		Title: "{{patient_name}} belum menandai obat {{local_label}}",
		Body:  "Kabar susulan: pengingat {{item_label}} jam {{local_label}} sudah tampil, tapi memang belum ditandai."},
	model.TplDoseLateReportUnreminded: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudienceObserver,
		Title: "{{patient_name}}: pengingat {{local_label}} gagal muncul",
		Body:  "Kabar susulan: pengingat {{item_label}} jam {{local_label}} tidak tampil di HP {{patient_name}}. Ini masalah aplikasi atau izin HP."},
	model.TplDeviceContactLost: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudienceObserver,
		Title: "{{patient_name}}: HP belum mengirim kabar",
		Body:  "HP {{patient_name}} belum tersambung lebih dari 12 jam. Mungkin mati atau tanpa internet, kabar obat menyusul saat tersambung."},
	model.TplProposalApplied: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudienceObserver,
		Title: "Usulan diterima",
		Body:  "Usulan perubahan kamu sudah diterapkan.",
		DialogMode: strPtr(DialogModeInfo), DialogBadge: strPtr("Diterima"), DialogTone: strPtr("success"), DialogIcon: strPtr("check"), DialogAction: strPtr("Lihat jadwal")},
	model.TplProposalRejected: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudienceObserver,
		Title: "Usulan ditolak",
		Body:  "Usulan perubahan kamu tidak diterapkan.",
		DialogMode: strPtr(DialogModeInfo), DialogBadge: strPtr("Ditolak"), DialogTone: strPtr("warning"), DialogIcon: strPtr("warning"), DialogAction: strPtr("Lihat jadwal")},
	model.TplProposalExpired: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudienceObserver,
		Title: "Usulan kedaluwarsa",
		Body:  "Usulan perubahan kamu tidak dikonfirmasi dalam 48 jam.",
		DialogMode: strPtr(DialogModeInfo), DialogBadge: strPtr("Kedaluwarsa"), DialogTone: strPtr("warning"), DialogIcon: strPtr("warning"), DialogAction: strPtr("Lihat jadwal")},
	model.TplLinkClaimed: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudiencePatient,
		Title: "Permintaan memantau",
		Body:  "{{observer_name}} ingin memantau jadwal obat kamu. Buka aplikasi untuk menyetujui atau menolak.",
		DialogMode: strPtr(DialogModeLinkApproval), DialogBadge: strPtr("Permintaan pantau"), DialogTone: strPtr("warning"), DialogIcon: strPtr("group")},
	model.TplLinkObserverDeleted: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudiencePatient,
		Title: "Pemantau berhenti",
		Body:  "{{observer_name}} tidak lagi memantau kamu karena akunnya dihapus.",
		DialogMode: strPtr(DialogModeInfo), DialogBadge: strPtr("Pembaruan keluarga"), DialogTone: strPtr("info"), DialogIcon: strPtr("group"), DialogAction: strPtr("Buka Keluarga")},
	model.TplProposalCreated: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudiencePatient,
		Title: "Usulan perubahan dari Penanggung Jawab",
		Body:  "Ada usulan perubahan menunggu konfirmasi kamu.",
		DialogMode: strPtr(DialogModeProposalDecision), DialogBadge: strPtr("Usulan baru"), DialogTone: strPtr("warning"), DialogIcon: strPtr("edit")},
	model.TplReminderDose: {Channel: model.TemplateChannelLocal, Audience: model.TemplateAudiencePatient,
		Title: "Waktunya minum {{medicine_name}}",
		Body:  "{{details}}"},
	model.TplReminderDoseImportant: {Channel: model.TemplateChannelLocal, Audience: model.TemplateAudiencePatient,
		Title: "Penting: minum {{medicine_name}}",
		Body:  "{{details}}. Diingatkan lagi tiap 10 menit sampai ditandai."},
	model.TplReminderDoseUrgent: {Channel: model.TemplateChannelLocal, Audience: model.TemplateAudiencePatient,
		Title: "Sekarang: minum {{medicine_name}}",
		Body:  "{{details}}. Alarm terus berbunyi sampai ditandai."},
	model.TplReminderRenotify: {Channel: model.TemplateChannelLocal, Audience: model.TemplateAudiencePatient,
		Title: "Belum ditandai: {{medicine_name}}",
		Body:  "Jadwal {{time}} masih menunggu. Sudah diminum?"},
	model.TplReminderPublic: {Channel: model.TemplateChannelLocal, Audience: model.TemplateAudiencePatient,
		Title: "Waktunya minum obat",
		Body:  "Jadwal {{time}}"},
	model.TplStockLow: {Channel: model.TemplateChannelLocal, Audience: model.TemplateAudiencePatient,
		Title: "Stok {{medicine_name}} hampir habis",
		Body:  "Sisa {{stock}}, cukup sekitar {{days}} hari lagi."},
	model.TplStockEmpty: {Channel: model.TemplateChannelLocal, Audience: model.TemplateAudiencePatient,
		Title: "Stok {{medicine_name}} habis",
		Body:  "Isi ulang supaya jadwal minum tidak terputus."},
	model.TplDeviceTransferRequest: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudiencePatient,
		Title: "Izinkan pindah ke HP lain?",
		Body:  "{{to_device_name}} ingin memakai akun kamu. Buka App Kita untuk menyetujui atau menolak. Tanpa jawaban, pindah otomatis disetujui dalam 24 jam."},
	model.TplSessionMoved: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudiencePatient,
		Title: "Akunmu dipindahkan ke HP lain",
		Body:  "Pengingat obat sekarang aktif di {{to_device_name}}. Pengingat di HP ini dihentikan."},
	model.TplControlWarTicket: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudienceObserver,
		Title: "{{patient_name}} butuh bantuan daftar antrean",
		Body:  "Pendaftaran {{control_label}} dibuka jam {{local_label}} (sekitar 15 menit lagi).",
		DialogMode: strPtr(DialogModeInfo), DialogBadge: strPtr("Bantu daftar antrean"), DialogTone: strPtr("warning"), DialogIcon: strPtr("warning"), DialogAction: strPtr("Lihat kabar")},
	model.TplControlUpcoming: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudienceObserver,
		Title: "Pengingat besok: {{patient_name}} ada jadwal kontrol",
		Body:  "{{control_label}} terjadwal {{local_date}} jam {{local_label}}.",
		DialogMode: strPtr(DialogModeInfo), DialogBadge: strPtr("Jadwal kontrol"), DialogTone: strPtr("info"), DialogIcon: strPtr("info"), DialogAction: strPtr("Lihat kabar")},
	model.TplControlReferralExpiring: {Channel: model.TemplateChannelPush, Audience: model.TemplateAudienceObserver,
		Title: "Rujukan {{patient_name}} segera berakhir",
		Body:  "Masa berlaku rujukan untuk {{control_label}} berakhir pada {{referral_date}}.",
		DialogMode: strPtr(DialogModeInfo), DialogBadge: strPtr("Rujukan BPJS"), DialogTone: strPtr("warning"), DialogIcon: strPtr("warning"), DialogAction: strPtr("Lihat kabar")},
}

// FallbackTemplates mengembalikan salinan fallback (kunci → template, Key & Locale terisi) untuk
// test yang membandingkannya dengan seed di DB.
func FallbackTemplates() map[string]model.NotificationTemplate {
	out := make(map[string]model.NotificationTemplate, len(fallbackTemplates))
	for k, t := range fallbackTemplates {
		out[k] = withKey(k, t)
	}
	return out
}

func withKey(key string, t model.NotificationTemplate) model.NotificationTemplate {
	t.Key = key
	t.Locale = model.TemplateLocaleDefault
	return t
}

func strPtr(s string) *string { return &s }
