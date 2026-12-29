package model

import "time"

type NotificationTemplate struct {
	Key          string    `gorm:"primaryKey" json:"key"`
	Locale       string    `gorm:"primaryKey" json:"locale"`
	Channel      string    `gorm:"not null" json:"channel"`
	Audience     string    `gorm:"not null" json:"audience"`
	Title        string    `gorm:"not null" json:"title"`
	Body         string    `gorm:"not null" json:"body"`
	Description  *string   `json:"description,omitempty"`
	DialogMode   *string   `json:"dialog_mode,omitempty"`
	DialogBadge  *string   `json:"dialog_badge,omitempty"`
	DialogTone   *string   `json:"dialog_tone,omitempty"`
	DialogIcon   *string   `json:"dialog_icon,omitempty"`
	DialogAction *string   `json:"dialog_action,omitempty"`
	UpdatedAt    time.Time `gorm:"not null" json:"updated_at"`
}

func (NotificationTemplate) TableName() string { return "notification_templates" }

const (
	TemplateChannelPush      = "push"
	TemplateChannelLocal     = "local"
	TemplateAudiencePatient  = "patient"
	TemplateAudienceObserver = "observer"
	TemplateLocaleDefault    = "id"
	TemplateUrgentSuffix     = ".urgent"
)
const (
	// Ke Observer, tentang dosis Patient.
	TplDoseDue                  = "dose.due"
	TplDoseDueImportant         = "dose.due.important"
	TplDoseDueUrgent            = "dose.due.urgent"
	TplDoseDueRepeat            = "dose.due.repeat"
	TplDoseDueRepeatUrgent      = "dose.due.repeat.urgent"
	TplDoseDueOffline           = "dose.due.offline"
	TplDoseDueOfflineUrgent     = "dose.due.offline.urgent"
	TplDoseMissed               = "dose.missed"
	TplDoseUnreminded           = "dose.unreminded"
	TplDoseNoReport             = "dose.no_report"
	TplDoseLateReportTaken      = "dose.late_report.taken"
	TplDoseLateReportSkipped    = "dose.late_report.skipped"
	TplDoseLateReportMissed     = "dose.late_report.missed"
	TplDoseLateReportUnreminded = "dose.late_report.unreminded"
	TplDeviceContactLost        = "device.contact_lost"
	TplDeviceTransferredEmpty   = "device.transferred_empty"
	TplBackupRecoveryRequest    = "backup.recovery_request"
	TplBackupRecoveryApproved   = "backup.recovery_approved"
	TplProposalApplied          = "proposal.applied"
	TplProposalRejected         = "proposal.rejected"
	TplProposalExpired          = "proposal.expired"

	TplLinkClaimed           = "link.claimed"
	TplLinkObserverDeleted   = "link.observer_deleted"
	TplProposalCreated       = "proposal.created"
	TplDeviceTransferRequest = "device.transfer_request"
	TplSessionMoved          = "session.moved"

	// Push ke Observer untuk jadwal kontrol dokter & daftar antrean (migrasi 00031).
	TplControlWarTicket        = "control.war_ticket"
	TplControlUpcoming         = "control.upcoming"
	TplControlReferralExpiring = "control.referral_expiring"
)

const (
	TplReminderDose          = "reminder.dose"
	TplReminderDoseImportant = "reminder.dose.important"
	TplReminderDoseUrgent    = "reminder.dose.urgent"
	TplReminderRenotify      = "reminder.renotify"
	TplReminderPublic        = "reminder.public"
	TplStockLow              = "stock.low"
	TplStockEmpty            = "stock.empty"
)

const (
	PriorityNormal    = "NORMAL"
	PriorityImportant = "IMPORTANT"
	PriorityUrgent    = "URGENT"
)

const (
	AndroidChannelFamilyAlert       = "family_alert"
	AndroidChannelFamilyAlertUrgent = "family_alert_urgent"
)

func AlertChannel(priority string) string {
	if priority == PriorityUrgent {
		return AndroidChannelFamilyAlertUrgent
	}
	return AndroidChannelFamilyAlert
}

type NotificationTemplateItem struct {
	Key       string    `json:"key"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	UpdatedAt time.Time `json:"updated_at"`
}
