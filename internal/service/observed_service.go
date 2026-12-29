package service

import (
	"app-kita/internal/config"
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	"gorm.io/gorm"
)

const (
	dateLayout = "2006-01-02"

	// contactLostAfter: HP aktif yang diam lebih lama dari ini dianggap CONTACT_LOST (§9.4).
	// Sama dengan ambang sweeper.
	contactLostAfter = 12 * time.Hour

	// Rentang riwayat per level (§12.3): View Basic hanya ringkasan 7 hari.
	historyDaysBasic = 7
	historyDaysFull  = 90
)

// Date source: dari mana tanggal "hari ini" untuk Patient ditentukan.
const (
	DateFromQuery    = "query"        // klien mengirim ?date=
	DateInferred     = "inferred"     // diturunkan dari occurrence terakhir Patient
	DateUTCFallback  = "utc_fallback" // Patient belum punya occurrence sama sekali
	maxPlausibleSkew = 14 * time.Hour // zona waktu dunia berada di UTC-12..UTC+14
)

// ObservedItem: satu dosis di layar Observer. item_id dan public_label hanya untuk VIEW_FULL ke
// atas (§12.3); View Basic hanya melihat jam dan status.
type ObservedItem struct {
	OccurrenceID string     `json:"occurrence_id"`
	DueAt        time.Time  `json:"due_at"`
	LocalLabel   string     `json:"local_label"`
	Status       string     `json:"status"`
	Priority     string     `json:"priority,omitempty"`
	SnoozedUntil *time.Time `json:"snoozed_until,omitempty"`
	ItemID       string     `json:"item_id,omitempty"`
	PublicLabel  *string    `json:"public_label,omitempty"`
}

// ObservedContact: bahan untuk menjelaskan layar kosong (P3, §9.4, §12.7). Layar Observer tidak
// boleh kosong tanpa kalimat: klien memilih kalimatnya dari state + schedule_covers_date.
type ObservedContact struct {
	State              string     `json:"state"`
	LastSeenAt         *time.Time `json:"last_seen_at"`
	LastSyncAt         *time.Time `json:"last_sync_at"`
	HorizonUntil       *time.Time `json:"horizon_until"`
	ScheduleCoversDate bool       `json:"schedule_covers_date"`
}

// ObservedControlVisit adalah tampilan aman privasi (P4) jadwal kontrol dokter untuk Observer.
// VIEW_BASIC tidak menerima PublicLabel; VIEW_FULL ke atas menerimanya.
type ObservedControlVisit struct {
	ID                    string     `json:"id"`
	PublicLabel           *string    `json:"public_label,omitempty"`
	Status                string     `json:"status"`
	TargetDate            *string    `json:"target_date,omitempty"`
	TicketOpenAt          *time.Time `json:"ticket_open_at,omitempty"`
	TicketOpenLabel       *string    `json:"ticket_open_label,omitempty"`
	ScheduledAt           *time.Time `json:"scheduled_at,omitempty"`
	ScheduledLocalDate    *string    `json:"scheduled_local_date,omitempty"`
	ScheduledLocalLabel   *string    `json:"scheduled_local_label,omitempty"`
	ReferralExpiresDate   *string    `json:"referral_expires_date,omitempty"`
	NeedHelpBooking       bool       `json:"need_help_booking"`
	KeyVersion            *int       `json:"key_version,omitempty"`
	EncryptedPayload      []byte     `json:"encrypted_payload,omitempty"`
	EncryptedNotesPayload []byte     `json:"encrypted_notes_payload,omitempty"`
}

// ObservedToday adalah balasan GET /observed/:patient_id/today.
type ObservedToday struct {
	LinkID          string                               `json:"link_id,omitempty"`
	PatientID       string                               `json:"patient_id"`
	PermissionLevel string                               `json:"permission_level"`
	Date            string                               `json:"date"`
	DateSource      string                               `json:"date_source"`
	Crypto          *model.ObservedCryptoBundle          `json:"crypto,omitempty"`
	ItemSecrets     map[string]model.EncryptedItemSecret `json:"item_secrets,omitempty"`
	Items             []ObservedItem                       `json:"items"`
	ControlVisits     []ObservedControlVisit               `json:"control_visits,omitempty"`
	Contact           ObservedContact                      `json:"contact"`
	MutedWhileOffline bool                                 `json:"muted_while_offline,omitempty"`
}

type StatusCounts struct {
	Taken      int `json:"taken"`
	Skipped    int `json:"skipped"`
	Missed     int `json:"missed"`
	Unreminded int `json:"unreminded"`
	// NoReport: jendela tutup tapi HP belum mengirim kabar sejak itu -- statusnya belum diketahui.
	NoReport int `json:"no_report"`
	Pending  int `json:"pending"`
}

// Adherence mengikuti rumus yang dikunci di §8.5: TAKEN / (TAKEN + SKIPPED + MISSED).
// UNREMINDED dan NO_REPORT keluar dari penyebut dan dilaporkan terpisah: yang pertama kegagalan
// aplikasi, yang kedua belum diketahui. nil kalau penyebutnya nol.
func (c StatusCounts) Adherence() *float64 {
	denom := c.Taken + c.Skipped + c.Missed
	if denom == 0 {
		return nil
	}
	v := math.Round(float64(c.Taken)/float64(denom)*10000) / 10000
	return &v
}

// AdherencePercent mengembalikan persen kepatuhan bulat (0..100) selaras rumus client.
func (c StatusCounts) AdherencePercent() *int {
	denom := c.Taken + c.Skipped + c.Missed
	if denom == 0 {
		return nil
	}
	v := c.Taken * 100 / denom
	return &v
}

func (c *StatusCounts) add(status string) {
	switch status {
	case model.StatusTaken:
		c.Taken++
	case model.StatusSkipped:
		c.Skipped++
	case model.StatusMissed:
		c.Missed++
	case model.StatusUnreminded:
		c.Unreminded++
	case model.StatusNoReport:
		c.NoReport++
	default:
		c.Pending++
	}
}

type ObservedDay struct {
	Date      string         `json:"date"`
	Counts    StatusCounts   `json:"counts"`
	Adherence *float64       `json:"adherence"`
	Items     []ObservedItem `json:"items,omitempty"` // hanya VIEW_FULL ke atas
}

// ObservedHistory adalah balasan GET /observed/:patient_id/history.
type ObservedHistory struct {
	PatientID        string          `json:"patient_id"`
	PermissionLevel  string          `json:"permission_level"`
	From             string          `json:"from"`
	To               string          `json:"to"`
	Totals           StatusCounts    `json:"totals"`
	Adherence        *float64        `json:"adherence"`
	AdherencePercent *int            `json:"adherence_percent"`
	StreakDays       int             `json:"streak_days"`
	Days             []ObservedDay   `json:"days"`
	Contact          ObservedContact `json:"contact"`
}

// FamilyOverviewSummary adalah ringkasan siap tampil untuk kartu Keluarga & header Beranda.
type FamilyOverviewSummary struct {
	ConnectedPeopleCount  int `json:"connected_people_count"`
	WatchingCount         int `json:"watching_count"`
	WatchersCount         int `json:"watchers_count"`
	MutualCount           int `json:"mutual_count"`
	PendingRequestsCount  int `json:"pending_requests_count"`
	PendingProposalsCount int `json:"pending_proposals_count"`
	NeedCheckCount        int `json:"need_check_count"`
}

// FamilyOverview adalah balasan GET /family/overview: menggabungkan daftar observers, observed,
// status harian semua anggota aktif, dan status baca lonceng dalam 1 request HTTP.
type FamilyOverview struct {
	Observers     []model.ObserverView        `json:"observers"`
	Observed      []model.ObservedPatientView `json:"observed"`
	ObservedToday map[string]ObservedToday    `json:"observed_today"`
	Summary       FamilyOverviewSummary       `json:"summary"`
	AlertsReadAt  *time.Time                  `json:"alerts_read_at"`
}

type ObservedService interface {
	// List: orang yang dipantau user ini (§12.7).
	List(ctx context.Context, observerID string) ([]model.ObservedPatientView, error)
	// Today: dosis Patient pada tanggal lokalnya. date kosong = "hari ini" menurut Patient.
	Today(ctx context.Context, observerID, patientID, date string) (*ObservedToday, error)
	// History: ringkasan per hari sampai hari ini menurut Patient, maksimal sesuai level.
	History(ctx context.Context, observerID, patientID string, days int) (*ObservedHistory, error)
	// Overview: ringkasan keluarga & status harian semua anggota aktif dalam 1 panggilan.
	Overview(ctx context.Context, userID string) (*FamilyOverview, error)
	// MarkAlertsRead mencatat bahwa pengguna sudah membaca notifikasi lonceng sampai saat ini.
	MarkAlertsRead(ctx context.Context, userID string) (time.Time, error)
	// SetOfflineMute mengatur apakah Observer membisukan pengulangan pengingat saat HP Patient offline.
	SetOfflineMute(ctx context.Context, observerID, patientID string, muted bool) (bool, error)
}

type observedService struct {
	links    repository.FamilyLinkRepository
	occ      repository.OccurrenceRepository
	users    repository.UserRepository
	devices  repository.DeviceRepository
	manage   repository.ManageRepository
	controls repository.ControlVisitRepository
	e2ee     repository.FamilyE2EERepository
	now      func() time.Time
}

func NewObservedService(links repository.FamilyLinkRepository, occ repository.OccurrenceRepository,
	users repository.UserRepository, devices repository.DeviceRepository) ObservedService {
	return &observedService{
		links: links, occ: occ, users: users, devices: devices,
		now: func() time.Time { return time.Now().UTC() },
	}
}

func NewObservedServiceWithManage(links repository.FamilyLinkRepository, occ repository.OccurrenceRepository,
	users repository.UserRepository, devices repository.DeviceRepository, manage repository.ManageRepository) ObservedService {
	return &observedService{
		links: links, occ: occ, users: users, devices: devices, manage: manage,
		now: func() time.Time { return time.Now().UTC() },
	}
}

func NewObservedServiceFull(links repository.FamilyLinkRepository, occ repository.OccurrenceRepository,
	users repository.UserRepository, devices repository.DeviceRepository,
	manage repository.ManageRepository, controls repository.ControlVisitRepository) ObservedService {
	return NewObservedServiceWithE2EE(links, occ, users, devices, manage, controls, nil)
}

func NewObservedServiceWithE2EE(links repository.FamilyLinkRepository, occ repository.OccurrenceRepository,
	users repository.UserRepository, devices repository.DeviceRepository,
	manage repository.ManageRepository, controls repository.ControlVisitRepository,
	e2ee repository.FamilyE2EERepository) ObservedService {
	return &observedService{
		links: links, occ: occ, users: users, devices: devices, manage: manage, controls: controls, e2ee: e2ee,
		now: func() time.Time { return time.Now().UTC() },
	}
}

func (s *observedService) List(ctx context.Context, observerID string) ([]model.ObservedPatientView, error) {
	views, err := s.links.ListObservedViews(ctx, observerID)
	if views == nil {
		views = []model.ObservedPatientView{}
	}
	return views, err
}

func (s *observedService) Today(ctx context.Context, observerID, patientID, date string) (*ObservedToday, error) {
	link, err := s.authorize(ctx, observerID, patientID)
	if err != nil {
		return nil, err
	}
	now := s.now()

	offset, hasOffset, err := s.localOffset(ctx, patientID, now)
	if err != nil {
		return nil, err
	}
	day, source, err := resolveDate(date, now, offset, hasOffset)
	if err != nil {
		return nil, err
	}

	rows, err := s.occ.FindForObserver(ctx, patientID, day, day)
	if err != nil {
		return nil, err
	}
	contact, err := s.contact(ctx, patientID, now, day, offset)
	if err != nil {
		return nil, err
	}

	full := link.PermissionLevel != model.LevelViewBasic
	items := make([]ObservedItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, toItem(r, full))
	}

	toObservedControl := func(cv model.ControlVisit) ObservedControlVisit {
		out := ObservedControlVisit{
			ID:                  cv.ID,
			Status:              cv.Status,
			TargetDate:          cv.TargetDate,
			TicketOpenAt:        cv.TicketOpenAt,
			TicketOpenLabel:     cv.TicketOpenLabel,
			ScheduledAt:         cv.ScheduledAt,
			ScheduledLocalDate:  cv.ScheduledLocalDate,
			ScheduledLocalLabel: cv.ScheduledLocalLabel,
			ReferralExpiresDate: cv.ReferralExpiresDate,
			NeedHelpBooking:     cv.NeedHelpBooking,
		}
		if full {
			out.PublicLabel = cv.PublicLabel
			out.KeyVersion = cv.KeyVersion
			out.EncryptedPayload = cv.EncryptedPayload
			out.EncryptedNotesPayload = cv.EncryptedNotesPayload
		}
		return out
	}

	var controls []ObservedControlVisit
	if s.controls != nil {
		if crows, err := s.controls.ListActiveForObserver(ctx, patientID); err == nil && len(crows) > 0 {
			controls = make([]ObservedControlVisit, 0, len(crows))
			for _, cv := range crows {
				controls = append(controls, toObservedControl(cv))
			}
		}
	}

	var cryptoBundle *model.ObservedCryptoBundle
	var itemSecrets map[string]model.EncryptedItemSecret
	var outLinkID string
	if full {
		outLinkID = link.ID
		if s.e2ee != nil {
			if b, err := s.e2ee.GetObservedCrypto(ctx, link.ID, patientID, CallerDeviceID(ctx)); err == nil {
				cryptoBundle = b
			} else {
				slog.Warn("observed Today gagal baca crypto bundle", "link_id", link.ID, "err", err)
			}
			if len(items) > 0 {
				seen := map[string]struct{}{}
				ids := make([]string, 0, len(items))
				for _, it := range items {
					if it.ItemID != "" {
						if _, ok := seen[it.ItemID]; !ok {
							seen[it.ItemID] = struct{}{}
							ids = append(ids, it.ItemID)
						}
					}
				}
				if sec, err := s.e2ee.ListItemSecrets(ctx, patientID, ids); err == nil {
					itemSecrets = sec
				} else {
					slog.Warn("observed Today gagal baca item secrets", "patient_id", patientID, "err", err)
				}
			}
			// Sertakan riwayat kontrol selesai yang secara eksplisit dibagikan catatannya (30 hari terakhir).
			if completed, err := s.e2ee.ListRecentSharedCompletedControls(ctx, patientID, now.AddDate(0, 0, -30), 5); err == nil && len(completed) > 0 {
				for _, cv := range completed {
					controls = append(controls, toObservedControl(cv))
				}
			}
		}
	}

	return &ObservedToday{
		LinkID: outLinkID, PatientID: patientID, PermissionLevel: link.PermissionLevel,
		Date: day, DateSource: source, Crypto: cryptoBundle, ItemSecrets: itemSecrets,
		Items: items, ControlVisits: controls, Contact: contact,
		MutedWhileOffline: link.MutedWhileOffline,
	}, nil
}

func (s *observedService) History(ctx context.Context, observerID, patientID string, days int) (*ObservedHistory, error) {
	link, err := s.authorize(ctx, observerID, patientID)
	if err != nil {
		return nil, err
	}
	full := link.PermissionLevel != model.LevelViewBasic
	maxDays := historyDaysBasic
	if full {
		maxDays = historyDaysFull
	}
	if days <= 0 || days > maxDays {
		days = maxDays
	}

	now := s.now()
	offset, hasOffset, err := s.localOffset(ctx, patientID, now)
	if err != nil {
		return nil, err
	}
	to, _, err := resolveDate("", now, offset, hasOffset)
	if err != nil {
		return nil, err
	}
	toDate, _ := time.Parse(dateLayout, to)
	from := toDate.AddDate(0, 0, -(days - 1)).Format(dateLayout)

	rows, err := s.occ.FindForObserver(ctx, patientID, from, to)
	if err != nil {
		return nil, err
	}
	contact, err := s.contact(ctx, patientID, now, to, offset)
	if err != nil {
		return nil, err
	}

	// Satu entri per hari dalam rentang, termasuk hari tanpa dosis -- "tidak ada data" pada hari
	// tertentu tetap terlihat sebagai baris kosong, bukan hilang dari grafik.
	byDate := make(map[string]*ObservedDay, days)
	out := make([]ObservedDay, days)
	for i := range out {
		d := toDate.AddDate(0, 0, -(days - 1 - i)).Format(dateLayout)
		out[i] = ObservedDay{Date: d}
		byDate[d] = &out[i]
	}
	var totals StatusCounts
	for _, r := range rows {
		// PRD §8.5: obat terarsip tidak masuk hitungan kepatuhan periode berjalan.
		if !r.ItemActive {
			continue
		}
		day := byDate[r.LocalDate.String()]
		if day == nil {
			continue
		}
		day.Counts.add(r.Status)
		totals.add(r.Status)
		if full {
			day.Items = append(day.Items, toItem(r, true))
		}
	}
	for i := range out {
		out[i].Adherence = out[i].Counts.Adherence()
	}

	return &ObservedHistory{
		PatientID: patientID, PermissionLevel: link.PermissionLevel,
		From: from, To: to, Totals: totals, Adherence: totals.Adherence(),
		AdherencePercent: totals.AdherencePercent(),
		StreakDays:       computeStreakDays(out),
		Days:             out, Contact: contact,
	}, nil
}

// computeStreakDays menghitung hari beruntun semua dosis diminum mundur dari hari terakhir (hari
// ini). Hari tanpa jadwal atau hanya berisi unreminded bersifat netral; hari ini yang masih
// berjalan belum memutus rantai (identik dengan StatsModel.kt di Android).
func computeStreakDays(days []ObservedDay) int {
	count := 0
	for i := len(days) - 1; i >= 0; i-- {
		c := days[i].Counts
		expected := c.Taken + c.Skipped + c.Missed + c.NoReport + c.Pending
		switch {
		case expected > 0 && c.Taken == expected:
			count++
		case expected <= 0:
			continue
		case i == len(days)-1:
			continue
		default:
			return count
		}
	}
	return count
}

func (s *observedService) Overview(ctx context.Context, userID string) (*FamilyOverview, error) {
	observers, err := s.links.ListObserverViews(ctx, userID)
	if err != nil {
		return nil, err
	}
	if observers == nil {
		observers = []model.ObserverView{}
	}

	observed, err := s.links.ListObservedViews(ctx, userID)
	if err != nil {
		return nil, err
	}
	if observed == nil {
		observed = []model.ObservedPatientView{}
	}

	observedToday := make(map[string]ObservedToday)
	watchingIDs := make(map[string]struct{})
	needCheck := 0
	for _, obs := range observed {
		if obs.Status != model.LinkActive {
			continue
		}
		watchingIDs[obs.PatientID] = struct{}{}
		today, err := s.Today(ctx, userID, obs.PatientID, "")
		if err != nil {
			if errors.Is(err, ErrLinkForbidden) {
				continue
			}
			slog.WarnContext(ctx, "family overview gagal muat today", "patient_id", obs.PatientID, "err", err)
			continue
		}
		observedToday[obs.PatientID] = *today
		if todayNeedsCheck(today) {
			needCheck++
		}
	}

	watchersIDs := make(map[string]struct{})
	pendingRequests := 0
	for _, o := range observers {
		switch o.Status {
		case model.LinkClaimed:
			pendingRequests++
		case model.LinkActive:
			watchersIDs[o.ObserverID] = struct{}{}
		}
	}

	people := make(map[string]struct{}, len(watchingIDs)+len(watchersIDs))
	mutual := 0
	for id := range watchingIDs {
		people[id] = struct{}{}
		if _, ok := watchersIDs[id]; ok {
			mutual++
		}
	}
	for id := range watchersIDs {
		people[id] = struct{}{}
	}

	pendingProposals := 0
	if s.manage != nil {
		if props, err := s.manage.ListPendingByPatient(ctx, userID, s.now()); err == nil {
			pendingProposals = len(props)
		}
	}

	var alertsReadAt *time.Time
	if u, err := s.users.FindByID(ctx, userID); err == nil && u != nil {
		alertsReadAt = u.AlertsReadAt
	}

	return &FamilyOverview{
		Observers:     observers,
		Observed:      observed,
		ObservedToday: observedToday,
		Summary: FamilyOverviewSummary{
			ConnectedPeopleCount:  len(people),
			WatchingCount:         len(watchingIDs),
			WatchersCount:         len(watchersIDs),
			MutualCount:           mutual,
			PendingRequestsCount:  pendingRequests,
			PendingProposalsCount: pendingProposals,
			NeedCheckCount:        needCheck,
		},
		AlertsReadAt: alertsReadAt,
	}, nil
}

func (s *observedService) MarkAlertsRead(ctx context.Context, userID string) (time.Time, error) {
	now := s.now()
	if err := s.users.MarkAlertsRead(ctx, userID, now); err != nil {
		return time.Time{}, err
	}
	return now, nil
}

func (s *observedService) SetOfflineMute(ctx context.Context, observerID, patientID string, muted bool) (bool, error) {
	link, err := s.authorize(ctx, observerID, patientID)
	if err != nil {
		return false, err
	}
	if err := s.links.SetMutedWhileOffline(ctx, link.ID, muted); err != nil {
		return false, err
	}
	return muted, nil
}

func todayNeedsCheck(t *ObservedToday) bool {
	if t == nil {
		return false
	}
	if t.Contact.State == model.ContactLost || t.Contact.State == model.ContactNoDevice {
		return true
	}
	for _, it := range t.Items {
		if it.Status == model.StatusMissed || it.Status == model.StatusNoReport || it.Status == model.StatusUnreminded {
			return true
		}
	}
	for _, cv := range t.ControlVisits {
		if cv.Status == model.ControlWaitingTicket && cv.NeedHelpBooking {
			return true
		}
	}
	return false
}

// authorize adalah inti ReBAC: dicek TIAP request supaya revoke berlaku seketika (§12.6). Bacaan
// yang lolos dicatat ke last_viewed_at untuk halaman "Siapa yang memantau saya".
func (s *observedService) authorize(ctx context.Context, observerID, patientID string) (*model.FamilyLink, error) {
	if !isUUID(patientID) {
		return nil, fmt.Errorf("%w: patient_id harus UUID", ErrValidation)
	}
	link, err := s.links.FindActiveLink(ctx, patientID, observerID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrLinkForbidden
	}
	if err != nil {
		return nil, err
	}
	if err := s.links.TouchLastViewed(ctx, link.ID, s.now()); err != nil {
		// Gagal mencatat bacaan tidak boleh menggagalkan bacaannya.
		slog.WarnContext(ctx, "gagal mencatat last_viewed_at", "link_id", link.ID, "err", err)
	}
	return link, nil
}

// localOffset menurunkan selisih jam lokal Patient terhadap UTC dari occurrence-nya sendiri:
// (local_date + local_label) - due_at. Server tetap tidak menyimpan zona waktu (§6.2); angka ini
// murni aritmetika di atas data yang sudah dihitung klien, jadi ikut berubah kalau Patient
// pindah zona dan jadwal barunya naik.
func (s *observedService) localOffset(ctx context.Context, patientID string, now time.Time) (time.Duration, bool, error) {
	anchor, err := s.occ.FindAnchor(ctx, patientID, now)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	hm, err := time.Parse("15:04", anchor.LocalLabel)
	if err != nil {
		return 0, false, nil
	}
	d := time.Time(anchor.LocalDate)
	local := time.Date(d.Year(), d.Month(), d.Day(), hm.Hour(), hm.Minute(), 0, 0, time.UTC)
	offset := local.Sub(anchor.DueAt.UTC()).Round(15 * time.Minute)
	if offset.Abs() > maxPlausibleSkew {
		return 0, false, nil
	}
	return offset, true, nil
}

func resolveDate(query string, now time.Time, offset time.Duration, hasOffset bool) (string, string, error) {
	if query != "" {
		if _, err := time.Parse(dateLayout, query); err != nil {
			return "", "", fmt.Errorf("%w: date harus berformat YYYY-MM-DD", ErrValidation)
		}
		return query, DateFromQuery, nil
	}
	if hasOffset {
		return now.Add(offset).Format(dateLayout), DateInferred, nil
	}
	return now.Format(dateLayout), DateUTCFallback, nil
}

func (s *observedService) contact(ctx context.Context, patientID string, now time.Time, day string, offset time.Duration) (ObservedContact, error) {
	user, err := s.users.FindByID(ctx, patientID)
	if err != nil {
		return ObservedContact{}, err
	}
	c := ObservedContact{LastSyncAt: user.LastSyncAt, HorizonUntil: user.HorizonUntil}

	// Jadwal hari itu sudah naik kalau horizon melewati akhir hari itu di jam lokal Patient.
	if d, err := time.Parse(dateLayout, day); err == nil && user.HorizonUntil != nil {
		dayEndUTC := d.Add(24 * time.Hour).Add(-offset)
		c.ScheduleCoversDate = !user.HorizonUntil.Before(dayEndUTC)
	}

	device, err := s.devices.FindLatestActive(ctx, patientID)
	switch {
	case err == nil:
		c.LastSeenAt = &device.LastSeenAt
	case !errors.Is(err, gorm.ErrRecordNotFound):
		return ObservedContact{}, err
	}

	switch {
	case user.LastSyncAt == nil:
		c.State = model.ContactNeverSynced
	case device == nil:
		c.State = model.ContactNoDevice
	case now.Sub(device.LastSeenAt) > config.ActiveMonitoringPolicy().ContactLostAfter:
		c.State = model.ContactLost
	default:
		c.State = model.ContactOK
	}
	return c, nil
}

func toItem(r model.ObservedOccurrence, full bool) ObservedItem {
	item := ObservedItem{
		OccurrenceID: r.ID,
		DueAt:        r.DueAt,
		LocalLabel:   r.LocalLabel,
		Status:       r.Status,
		Priority:     r.Priority,
		SnoozedUntil: r.SnoozedUntil,
	}
	if full {
		item.ItemID = r.ItemID
		item.PublicLabel = r.PublicLabel
	}
	return item
}
