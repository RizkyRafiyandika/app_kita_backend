package service

import (
	"app-kita/internal/authn"
	"app-kita/internal/cache"
	"app-kita/internal/model"
	"app-kita/internal/notifier"
	"app-kita/internal/repository"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

const (
	// accountRetention: akun yang dihapus disimpan selama ini sebelum dihapus permanen (§12.6).
	accountRetention = 30 * 24 * time.Hour
	purgeBatch       = 100
)

type AccountService interface {
	// DeleteAccount (§12.6): deleted_at diisi, semua sesi dicabut, semua device dilepas, semua
	// relasi jadi 'revoked' dan proposal pending-nya batal. Patient yang dipantau akun ini
	// diberi tahu; Observer yang memantau akun ini tidak (revoke tetap senyap).
	DeleteAccount(ctx context.Context, p authn.Principal, password string) error
	// PurgeDeleted menghapus permanen akun yang sudah dihapus lebih dari 30 hari.
	PurgeDeleted(ctx context.Context) (int, error)
}

type accountService struct {
	repo repository.AccountRepository
	now  func() time.Time
}

func NewAccountService(repo repository.AccountRepository) AccountService {
	return &accountService{repo: repo, now: func() time.Time { return time.Now().UTC() }}
}

func (s *accountService) DeleteAccount(ctx context.Context, p authn.Principal, password string) error {
	if password == "" {
		return fmt.Errorf("%w: password wajib diisi untuk menghapus akun", ErrValidation)
	}
	now := s.now()

	var denied error
	err := s.repo.Transaction(ctx, func(tx repository.AccountRepository) error {
		user, err := tx.FindActiveUserForUpdate(ctx, p.UserID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			denied = authn.ErrTokenInvalid
			return nil
		}
		if err != nil {
			return err
		}
		// Konfirmasi ulang dengan password: access token curian saja tidak cukup untuk
		// menghapus seluruh riwayat seseorang.
		if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)) != nil {
			denied = ErrInvalidCredentials
			return nil
		}

		if err := tx.MarkDeleted(ctx, user.ID, now); err != nil {
			return err
		}
		if err := tx.RevokeAllSessions(ctx, user.ID, model.RevokeAccountDeleted, now); err != nil {
			return err
		}
		if err := tx.DetachAllDevices(ctx, user.ID); err != nil {
			return err
		}
		if err := tx.DropUnsentOutbox(ctx, user.ID); err != nil {
			return err
		}

		links, err := tx.OpenLinksOf(ctx, user.ID)
		if err != nil {
			return err
		}
		for i := range links {
			l := &links[i]
			if err := tx.RevokeLink(ctx, l.ID, now); err != nil {
				return err
			}
			if err := tx.CancelPendingProposalsByLink(ctx, l.ID, now); err != nil {
				return err
			}
			level := l.PermissionLevel
			if err := tx.InsertAudit(ctx, auditRow(l.ID, &user.ID, model.AuditRevoke, &level, nil, now)); err != nil {
				return err
			}
			// Observer menghapus akun -> Patient diberi tahu (§12.6). Kebalikannya tidak:
			// Observer tidak pernah diberi tahu bahwa aksesnya berakhir.
			if l.Status == model.LinkActive && l.ObserverID != nil && *l.ObserverID == user.ID {
				msg := notifier.Render(ctx, model.TplLinkObserverDeleted,
					notifier.Vars{"observer_name": nameOr(user.DisplayName, "Salah satu keluarga")})
				if err := tx.EnqueueOutbox(ctx, &model.NotificationOutbox{
					ID:           newID(),
					TargetUserID: l.PatientID,
					DedupeKey:    "observer_deleted:" + l.ID,
					Payload: model.NotifPayload{
						Title: msg.Title,
						Body:  msg.Body,
						Data: notifier.WithTemplateDialog(msg, map[string]string{
							"type": "observer_deleted", "link_id": l.ID,
							notifier.DataKeyChannel:   model.AndroidChannelFamilyAlert,
							notifier.DataKeyRoute:     notifier.RouteFamily,
							notifier.DataKeyRefresh:   "family",
							notifier.DataKeyDedupeKey: "observer_deleted:" + l.ID,
						}),
					},
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if denied == nil {
		cache.InvalidateSessionUser(ctx, p.UserID)
		cache.InvalidateFamilyPatient(ctx, p.UserID)
		notifier.WakeOutbox()
	}
	return denied
}

func (s *accountService) PurgeDeleted(ctx context.Context) (int, error) {
	ids, err := s.repo.PurgeCandidates(ctx, s.now().Add(-accountRetention), purgeBatch)
	if err != nil {
		return 0, err
	}
	purged := 0
	var firstErr error
	for _, id := range ids {
		// Satu transaksi per akun: satu akun yang gagal tidak menahan yang lain.
		err := s.repo.Transaction(ctx, func(tx repository.AccountRepository) error {
			return tx.Purge(ctx, id)
		})
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("purge user %s: %w", id, err)
			}
			continue
		}
		purged++
	}
	return purged, firstErr
}

func nameOr(name, fallback string) string {
	if strings.TrimSpace(name) == "" {
		return fallback
	}
	return name
}
