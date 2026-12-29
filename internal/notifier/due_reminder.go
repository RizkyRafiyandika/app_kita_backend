package notifier

import (
	"app-kita/internal/config"
	"app-kita/internal/model"
	"context"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// MaxPushCipherBytes menjaga ukuran payload data FCM tetap aman jauh di bawah batas 4 KB
	// (1500 byte mentah ≈ 2000 byte base64, menyisakan ruang lega untuk judul, body, & metadata).
	MaxPushCipherBytes = 1500

	dueRemindIntervalImportant = 10 * time.Minute
	dueRemindIntervalUrgent    = 5 * time.Minute

	dueRemindMaxNormal    = 1
	dueRemindMaxImportant = 6
	dueRemindMaxUrgent    = 12

	dueRemindTTLNormalMax = 30 * time.Minute
	dueRemindTTLImportant = 9 * time.Minute
	dueRemindTTLUrgent    = 4 * time.Minute
	dueRemindTTLMin       = time.Minute

	doseDismissTTLSeconds = 180
)

// NormalizePriority memetakan nilai kosong/asing ke NORMAL.
func NormalizePriority(p string) string {
	switch strings.ToUpper(strings.TrimSpace(p)) {
	case model.PriorityUrgent:
		return model.PriorityUrgent
	case model.PriorityImportant:
		return model.PriorityImportant
	default:
		return model.PriorityNormal
	}
}

// DueReminderPolicy mengembalikan batas total kirim, jeda pengulangan, dan TTL default per urgensi.
//   - NORMAL:    1× di awal saja (tanpa pengulangan).
//   - IMPORTANT: maks 6× total, jeda 10 menit (TTL 9 menit agar tidak menumpuk saat baru online).
//   - URGENT:    maks 12× total, jeda 5 menit (TTL 4 menit).
func DueReminderPolicy(priority string) (maxCount int, interval time.Duration, ttl time.Duration) {
	switch NormalizePriority(priority) {
	case model.PriorityUrgent:
		return dueRemindMaxUrgent, dueRemindIntervalUrgent, dueRemindTTLUrgent
	case model.PriorityImportant:
		return dueRemindMaxImportant, dueRemindIntervalImportant, dueRemindTTLImportant
	default:
		return dueRemindMaxNormal, 0, dueRemindTTLNormalMax
	}
}

// NextDueRemindAt menghitung jadwal pengingat berikutnya setelah pengiriman ke-nextCount.
// Mengembalikan nil jika batas maksimal sudah tercapai atau melewati akhir jendela dosis.
func NextDueRemindAt(priority string, nextCount int, now, closedAt time.Time) *time.Time {
	maxCount, interval, _ := DueReminderPolicy(priority)
	if interval <= 0 || nextCount >= maxCount {
		return nil
	}
	next := now.Add(interval)
	if !next.Before(closedAt) {
		return nil
	}
	return &next
}

// SnoozedRemindAt menghitung jadwal pengingat berikutnya saat Patient menunda dosis.
// Mengembalikan nil jika dosis sudah mencapai batas ulang atau snooze melewati akhir jendela.
func SnoozedRemindAt(priority string, currentCount int, snoozedUntil *time.Time, now, closedAt time.Time) *time.Time {
	maxCount, _, _ := DueReminderPolicy(priority)
	if currentCount >= maxCount {
		return nil
	}
	var next time.Time
	if snoozedUntil != nil {
		next = snoozedUntil.UTC()
	} else {
		next = now.Add(dueRemindIntervalImportant)
	}
	if !next.Before(closedAt) {
		return nil
	}
	return &next
}

// IsPatientOffline mengembalikan true jika HP Patient belum pernah sync atau terakhir sync lebih
// dari 1 menit sebelum jam obat (toleransi skew jam selaras ClaimDueRemindersByIDs).
func IsPatientOffline(lastSyncAt *time.Time, dueAt time.Time) bool {
	return lastSyncAt == nil || lastSyncAt.Before(dueAt.Add(-time.Minute))
}

// SlotLabel menghasilkan label aman-privasi yang identik dengan `observedDisplayLabels()` di Android
// (Pagi 04–10, Siang 11–14, Sore 15–17, Malam 18–03).
func SlotLabel(slotIndex, slotTotal int, localLabel string) string {
	part := partOfDayLabel(localLabel)
	suffix := ""
	if part != "" {
		suffix = " (" + part + ")"
	}
	if slotTotal > 1 && slotIndex > 0 {
		return fmt.Sprintf("Obat %d%s", slotIndex, suffix)
	}
	return "Obat" + suffix
}

func partOfDayLabel(localLabel string) string {
	idx := strings.IndexByte(localLabel, ':')
	if idx <= 0 {
		return ""
	}
	hour, err := strconv.Atoi(localLabel[:idx])
	if err != nil {
		return ""
	}
	switch {
	case hour >= 4 && hour <= 10:
		return "Pagi"
	case hour >= 11 && hour <= 14:
		return "Siang"
	case hour >= 15 && hour <= 17:
		return "Sore"
	default:
		return "Malam"
	}
}

// BuildDoseDueItem membentuk antrean push `dose_due` per Observer sesuai level izinnya.
//   - VIEW_BASIC: hanya menerima label slot (`Obat 1 (Pagi)`), tanpa item_id/public_label/ciphertext.
//   - VIEW_FULL / MANAGE_LIMITED: memakai fallback label + menyertakan ciphertext E2EE agar Android
//     dapat mendekripsi nama obat secara lokal tanpa server pernah melihat plaintext.
func BuildDoseDueItem(
	ctx context.Context,
	c *model.DueReminderCandidate,
	obs model.ActiveObserver,
	nextCount int,
	now time.Time,
) *model.NotificationOutbox {
	priority := NormalizePriority(c.Priority)
	_, _, baseTTL := DueReminderPolicy(priority)
	ttl := baseTTL
	if rem := c.ClosedAt().Sub(now); rem < ttl {
		ttl = rem
	}
	if ttl < dueRemindTTLMin {
		ttl = dueRemindTTLMin
	}

	full := obs.PermissionLevel != model.LevelViewBasic
	slot := SlotLabel(c.SlotIndex, c.SlotTotal, c.LocalLabel)
	fallbackLabel := slot
	if full {
		if pub := strings.TrimSpace(c.ItemLabel); pub != "" {
			fallbackLabel = pub
		}
	}

	patientName := strings.TrimSpace(c.PatientName)
	if patientName == "" {
		patientName = "keluarga kamu"
	}

	offline := IsPatientOffline(c.LastSyncAt, c.DueAt)
	tplKey := dueTemplateKey(priority, nextCount, offline)
	msg := Render(ctx, tplKey, Vars{
		"patient_name": patientName,
		"item_label":   fallbackLabel,
		"local_label":  c.LocalLabel,
	})

	dedupeKey := fmt.Sprintf("%s:%s:due:%d", c.ID, obs.ObserverID, nextCount)
	data := map[string]string{
		"type":              model.NotifDoseDue,
		DataKeyOccurrenceID: c.ID,
		"patient_id":        c.PatientID,
		DataKeyPriority:     priority,
		DataKeyChannel:      model.AlertChannel(priority),
		DataKeyRoute:        RouteObserved(c.PatientID),
		DataKeyRefresh:      "observed_today",
		DataKeyDedupeKey:    dedupeKey,
		"due_at":            c.DueAt.UTC().Format(time.RFC3339),
		"window_min":        strconv.Itoa(c.WindowMin),
		"local_label":       c.LocalLabel,
		"remind_count":      strconv.Itoa(nextCount),
		"permission_level":  obs.PermissionLevel,
		"fallback_label":    fallbackLabel,
	}
	if offline {
		data["patient_offline"] = "1"
		if c.LastSyncAt != nil {
			data["last_sync_at"] = c.LastSyncAt.UTC().Format(time.RFC3339)
		}
		if nextCount >= config.ActiveMonitoringPolicy().OfflineMuteActionMinRemind {
			data["suggest_pause"] = "1"
			data["pause_action_label"] = "Jeda sampai aktif"
		}
	}
	if full {
		data["item_id"] = c.ItemID
		if c.KeyVersion != nil && len(c.EncryptedPayload) > 0 && len(c.EncryptedPayload) <= MaxPushCipherBytes {
			data["key_version"] = strconv.Itoa(*c.KeyVersion)
			data["encrypted_payload"] = base64.StdEncoding.EncodeToString(c.EncryptedPayload)
		}
	}

	payloadData := WithTemplateDialog(msg, data)
	if offline {
		switch priority {
		case model.PriorityUrgent:
			payloadData[DataKeyDialogTone] = "danger"
		case model.PriorityImportant:
			payloadData[DataKeyDialogTone] = "warning"
		default:
			payloadData[DataKeyDialogTone] = "info"
		}
	}

	return &model.NotificationOutbox{
		ID:           uuid.Must(uuid.NewV7()).String(),
		TargetUserID: obs.ObserverID,
		DedupeKey:    dedupeKey,
		Payload: model.NotifPayload{
			Title:      msg.Title,
			Body:       msg.Body,
			Data:       payloadData,
			TTLSeconds: int(ttl / time.Second),
		},
	}
}

func dueTemplateKey(priority string, nextCount int, offline bool) string {
	if offline {
		if priority == model.PriorityUrgent {
			return model.TplDoseDueOfflineUrgent
		}
		return model.TplDoseDueOffline
	}
	if nextCount > 1 {
		if priority == model.PriorityUrgent {
			return model.TplDoseDueRepeatUrgent
		}
		return model.TplDoseDueRepeat
	}
	switch priority {
	case model.PriorityUrgent:
		return model.TplDoseDueUrgent
	case model.PriorityImportant:
		return model.TplDoseDueImportant
	default:
		return model.TplDoseDue
	}
}

// BuildDoseDismissItem membentuk data-message senyap untuk menghentikan dering/overlay/notifikasi
// di HP Observer saat Patient menandai obat (TAKEN/SKIPPED/SNOOZED) atau menonaktifkan kabar.
func BuildDoseDismissItem(patientID, occurrenceID, observerID, reason string) *model.NotificationOutbox {
	return &model.NotificationOutbox{
		ID:           uuid.Must(uuid.NewV7()).String(),
		TargetUserID: observerID,
		DedupeKey:    fmt.Sprintf("%s:%s:dismiss:%s:%s", occurrenceID, observerID, reason, uuid.Must(uuid.NewV7()).String()),
		Payload: model.NotifPayload{
			Data: map[string]string{
				"type":              model.NotifDoseDismiss,
				DataKeyOccurrenceID: occurrenceID,
				"patient_id":        patientID,
				"reason":            reason,
				DataKeyRefresh:      "observed_today",
			},
			TTLSeconds: doseDismissTTLSeconds,
		},
	}
}
