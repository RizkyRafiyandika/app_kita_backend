package service

import (
	"app-kita/internal/authn"
	"app-kita/internal/cache"
	"app-kita/internal/mailer"
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

var (
	// ErrInvalidOTP: kode salah, kedaluwarsa, sudah dipakai, kebanyakan tebakan, atau emailnya
	// tidak terdaftar. Sengaja satu pesan supaya tidak membocorkan email mana yang terdaftar.
	ErrInvalidOTP = errors.New("kode salah atau sudah tidak berlaku, minta kode baru kalau perlu")
	// ErrOTPCooldown: minta kode terlalu sering. Hanya dikembalikan ke pengguna yang sudah login;
	// lupa password diam saja supaya tidak membocorkan email terdaftar.
	ErrOTPCooldown = errors.New("tunggu sebentar sebelum meminta kode baru")
	// ErrEmailAlreadyVerified: minta kode verifikasi padahal email sudah terverifikasi.
	ErrEmailAlreadyVerified = errors.New("email sudah terverifikasi")
)

const (
	otpTTL           = 10 * time.Minute
	otpMaxAttempts   = 5
	otpCooldown      = time.Minute
	otpHourlyLimit   = 5
	otpRetention     = 24 * time.Hour
	emailSendTimeout = 20 * time.Second
	// otpBcryptCost: 6 digit = sejuta kemungkinan. Cost 10 (~70 ms) membuat menebak semuanya dari
	// DB yang bocor butuh berjam-jam, jauh lebih lama dari umur kode 10 menit.
	otpBcryptCost = 10
)

type EmailConfig struct {
	OTPCost      int // bcrypt kode OTP; test memakai bcrypt.MinCost
	PasswordCost int // bcrypt password baru saat reset
	Now          func() time.Time
	// Async menjalankan pengiriman email di luar request. Test mengisinya dengan fungsi yang
	// langsung memanggil f supaya hasilnya bisa diperiksa.
	Async func(f func())
}

// EmailService: verifikasi email dan lupa password lewat kode OTP (auth.md §1.13).
type EmailService interface {
	RequestVerification(ctx context.Context, p authn.Principal) error
	ConfirmVerification(ctx context.Context, p authn.Principal, code string) error
	// ForgotPassword selalu berhasil (kecuali format email salah), terdaftar atau tidak.
	ForgotPassword(ctx context.Context, email string) error
	ResetPassword(ctx context.Context, req *model.ResetPasswordRequest) error
	// RequestTransferCode: HP TUJUAN minta kode untuk pindah tanpa persetujuan HP lama (hilang /
	// di-reset). Hanya untuk permintaan pindah miliknya yang masih pending.
	RequestTransferCode(ctx context.Context, p authn.Principal, transferID string) error
	// ConfirmTransferCode: kode cocok = pindah langsung selesai, tanpa paket data (data obat hanya
	// ada di HP lama). Email ikut terverifikasi karena kodenya terbukti diterima.
	ConfirmTransferCode(ctx context.Context, p authn.Principal, transferID, code string) (*model.TransferView, error)
	PurgeExpiredOTPs(ctx context.Context) (int, error)
}

type emailService struct {
	repo      repository.AuthRepository
	mail      mailer.Mailer
	cfg       EmailConfig
	dummyHash []byte
	// transfers: jalur penyelesaian pindah HP yang sama dengan Izinkan / persetujuan otomatis.
	transfers *deviceTransferService
}

func NewEmailService(repo repository.AuthRepository, mail mailer.Mailer, cfg EmailConfig) EmailService {
	if cfg.OTPCost == 0 {
		cfg.OTPCost = otpBcryptCost
	}
	if cfg.PasswordCost == 0 {
		cfg.PasswordCost = defaultBcryptCost
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	if cfg.Async == nil {
		cfg.Async = func(f func()) { go f() }
	}
	dummy, err := bcrypt.GenerateFromPassword([]byte("000000"), cfg.OTPCost)
	if err != nil {
		panic(fmt.Sprintf("email: bcrypt cost %d tidak valid: %v", cfg.OTPCost, err))
	}
	transfers := &deviceTransferService{repo: repo, cfg: DeviceTransferConfig{AutoApproveAfter: defaultTransferAutoApprove, Now: cfg.Now}}
	return &emailService{repo: repo, mail: mail, cfg: cfg, dummyHash: dummy, transfers: transfers}
}

func (s *emailService) RequestVerification(ctx context.Context, p authn.Principal) error {
	user, err := s.repo.FindUserByID(ctx, p.UserID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return authn.ErrTokenInvalid
	}
	if err != nil {
		return err
	}
	if user.EmailVerifiedAt != nil {
		return ErrEmailAlreadyVerified
	}
	code, err := s.issue(ctx, user.ID, model.OTPVerifyEmail)
	if err != nil {
		return err
	}
	bg := context.WithoutCancel(ctx)
	s.cfg.Async(func() { s.send(bg, user, model.OTPVerifyEmail, otpEmail(model.OTPVerifyEmail, code)) })
	return nil
}

func (s *emailService) ConfirmVerification(ctx context.Context, p authn.Principal, code string) error {
	code, err := normalizeOTP(code)
	if err != nil {
		return err
	}
	user, err := s.repo.FindUserByID(ctx, p.UserID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return authn.ErrTokenInvalid
	}
	if err != nil {
		return err
	}
	if user.EmailVerifiedAt != nil {
		return nil // dikirim dua kali (respons pertama hilang di jalan): tetap sukses
	}

	now := s.cfg.Now()
	var ok bool
	err = s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
		var err error
		if ok, err = s.checkCode(ctx, tx, user.ID, model.OTPVerifyEmail, code, now); err != nil || !ok {
			return err
		}
		return tx.SetEmailVerified(ctx, user.ID, now)
	})
	if err != nil {
		return err
	}
	if !ok {
		return ErrInvalidOTP
	}
	cache.InvalidateSessionUser(ctx, user.ID)
	return nil
}

func (s *emailService) ForgotPassword(ctx context.Context, email string) error {
	email, err := validateEmail(email)
	if err != nil {
		return err
	}
	user, err := s.repo.FindUserByEmail(ctx, email)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	// Email yang belum terverifikasi bisa saja salah ketik milik orang lain: jangan kirimi kode reset.
	if user.EmailVerifiedAt == nil {
		return nil
	}
	// Membuat kode (bcrypt) juga di latar belakang, supaya waktu respons email terdaftar dan tidak
	// terdaftar sama.
	bg := context.WithoutCancel(ctx)
	s.cfg.Async(func() {
		code, err := s.issue(bg, user.ID, model.OTPResetPassword)
		if errors.Is(err, ErrOTPCooldown) {
			return
		}
		if err != nil {
			slog.ErrorContext(bg, "email: gagal membuat kode reset password", "user_id", user.ID, "err", err)
			return
		}
		s.send(bg, user, model.OTPResetPassword, otpEmail(model.OTPResetPassword, code))
	})
	return nil
}

// ResetPassword mengganti password lalu mencabut SEMUA sesi (orang yang tahu password lama ikut
// keluar). Status HP aktif sengaja tidak diubah: login di HP lain tetap harus lewat pindah HP.
func (s *emailService) ResetPassword(ctx context.Context, req *model.ResetPasswordRequest) error {
	if err := validatePassword(req.NewPassword); err != nil {
		return err
	}
	code, err := normalizeOTP(req.Code)
	if err != nil {
		return err
	}
	user, err := s.repo.FindUserByEmail(ctx, NormalizeEmail(req.Email))
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if user == nil || user.EmailVerifiedAt == nil {
		// Waktu respons disamakan dengan email terdaftar yang kodenya salah.
		_ = bcrypt.CompareHashAndPassword(s.dummyHash, []byte(code))
		return ErrInvalidOTP
	}

	now := s.cfg.Now()
	var ok bool
	err = s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
		var err error
		if ok, err = s.checkCode(ctx, tx, user.ID, model.OTPResetPassword, code, now); err != nil || !ok {
			return err
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), s.cfg.PasswordCost)
		if err != nil {
			return err
		}
		if err := tx.UpdatePasswordHash(ctx, user.ID, string(hash)); err != nil {
			return err
		}
		return tx.RevokeUserSessions(ctx, user.ID, model.RevokePasswordReset, now)
	})
	if err != nil {
		return err
	}
	if !ok {
		return ErrInvalidOTP
	}
	cache.InvalidateSessionUser(ctx, user.ID)
	return nil
}

func (s *emailService) RequestTransferCode(ctx context.Context, p authn.Principal, transferID string) error {
	// act memastikan permintaan itu milik HP ini (tujuan) dan masih pending.
	if _, err := s.transfers.act(ctx, p, transferID, isTransferTarget(p), noTransferChange); err != nil {
		return err
	}
	user, err := s.repo.FindUserByID(ctx, p.UserID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return authn.ErrTokenInvalid
	}
	if err != nil {
		return err
	}
	code, err := s.issue(ctx, user.ID, model.OTPDeviceTransfer)
	if err != nil {
		return err
	}
	bg := context.WithoutCancel(ctx)
	s.cfg.Async(func() { s.send(bg, user, model.OTPDeviceTransfer, otpEmail(model.OTPDeviceTransfer, code)) })
	return nil
}

func (s *emailService) ConfirmTransferCode(ctx context.Context, p authn.Principal, transferID, code string) (*model.TransferView, error) {
	code, err := normalizeOTP(code)
	if err != nil {
		return nil, err
	}
	user, err := s.repo.FindUserByID(ctx, p.UserID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, authn.ErrTokenInvalid
	}
	if err != nil {
		return nil, err
	}

	var ok bool
	view, err := s.transfers.act(ctx, p, transferID, isTransferTarget(p),
		func(ctx context.Context, tx repository.AuthRepository, t *model.DeviceTransfer, now time.Time) error {
			var err error
			if ok, err = s.checkCode(ctx, tx, p.UserID, model.OTPDeviceTransfer, code, now); err != nil || !ok {
				return err // tebakan salah tetap di-commit supaya batas 5 percobaan berlaku
			}
			if err := tx.SetEmailVerified(ctx, p.UserID, now); err != nil {
				return err
			}
			return s.transfers.complete(ctx, tx, t, now, false)
		})
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrInvalidOTP
	}

	// Pemberitahuan ke email akun: kalau bukan pemiliknya yang memindahkan, ia tahu dan bisa
	// merebut kembali lewat lupa password (emailnya kini terverifikasi).
	device := unknownDeviceName
	if view.ToDevice.DeviceName != nil && *view.ToDevice.DeviceName != "" {
		device = *view.ToDevice.DeviceName
	}
	bg := context.WithoutCancel(ctx)
	s.cfg.Async(func() { s.send(bg, user, model.EmailNoticeDeviceMoved, deviceMovedEmail(device)) })
	return view, nil
}

func isTransferTarget(p authn.Principal) func(*model.DeviceTransfer) bool {
	return func(t *model.DeviceTransfer) bool { return t.ToDeviceID == p.DeviceID }
}

// noTransferChange: hanya memakai pemeriksaan act (milik HP ini & masih pending).
func noTransferChange(context.Context, repository.AuthRepository, *model.DeviceTransfer, time.Time) error {
	return nil
}

func (s *emailService) PurgeExpiredOTPs(ctx context.Context) (int, error) {
	n, err := s.repo.DeleteEmailOTPsBefore(ctx, s.cfg.Now().Add(-otpRetention))
	return int(n), err
}

// issue membuat kode baru (kode lama dengan purpose sama jadi tidak berlaku) dan mengembalikan
// kodenya untuk dikirim. Terlalu sering → ErrOTPCooldown.
func (s *emailService) issue(ctx context.Context, userID, purpose string) (string, error) {
	now := s.cfg.Now()
	recent, err := s.repo.CountEmailOTPsSince(ctx, userID, purpose, now.Add(-otpCooldown))
	if err != nil {
		return "", err
	}
	hourly, err := s.repo.CountEmailOTPsSince(ctx, userID, purpose, now.Add(-time.Hour))
	if err != nil {
		return "", err
	}
	if recent > 0 || hourly >= otpHourlyLimit {
		return "", ErrOTPCooldown
	}

	code := newOTPCode()
	hash, err := bcrypt.GenerateFromPassword([]byte(code), s.cfg.OTPCost)
	if err != nil {
		return "", err
	}
	err = s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
		if err := tx.InvalidateEmailOTPs(ctx, userID, purpose, now); err != nil {
			return err
		}
		return tx.CreateEmailOTP(ctx, &model.EmailOTP{
			ID:        newID(),
			UserID:    userID,
			Purpose:   purpose,
			CodeHash:  string(hash),
			ExpiresAt: now.Add(otpTTL),
			CreatedAt: now,
		})
	})
	if err != nil {
		return "", err
	}
	return code, nil
}

// checkCode mencocokkan kode dengan kode terbaru yang berlaku. Tebakan salah tetap dicatat
// (transaksi pemanggil harus di-commit walau ok=false), supaya batas 5 percobaan berlaku.
func (s *emailService) checkCode(ctx context.Context, tx repository.AuthRepository, userID, purpose, code string, now time.Time) (bool, error) {
	otp, err := tx.LatestEmailOTPForUpdate(ctx, userID, purpose)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		_ = bcrypt.CompareHashAndPassword(s.dummyHash, []byte(code))
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !now.Before(otp.ExpiresAt) || otp.Attempts >= otpMaxAttempts {
		return false, nil
	}
	if bcrypt.CompareHashAndPassword([]byte(otp.CodeHash), []byte(code)) != nil {
		return false, tx.IncrementEmailOTPAttempts(ctx, otp.ID)
	}
	return true, tx.ConsumeEmailOTP(ctx, otp.ID, now)
}

// send mengirim email lalu mencatat hasilnya di email_messages. Gagal kirim hanya dicatat:
// pengguna bisa meminta kode baru setelah jeda.
func (s *emailService) send(ctx context.Context, user *model.User, purpose string, msg mailer.Message) {
	ctx, cancel := context.WithTimeout(ctx, emailSendTimeout)
	defer cancel()

	msg.To = user.Email
	id, sendErr := s.mail.Send(ctx, msg)

	userID, now := user.ID, s.cfg.Now()
	record := &model.EmailMessage{
		ID:        newID(),
		UserID:    &userID,
		Purpose:   purpose,
		Provider:  s.mail.Provider(),
		Status:    model.EmailSent,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if sendErr != nil {
		text := sendErr.Error()
		record.Status, record.Error = model.EmailFailed, &text
		slog.ErrorContext(ctx, "email: gagal mengirim", "purpose", purpose, "user_id", user.ID, "err", sendErr)
	} else {
		record.ProviderMessageID = &id
	}
	if err := s.repo.CreateEmailMessage(ctx, record); err != nil {
		slog.ErrorContext(ctx, "email: gagal mencatat pengiriman", "purpose", purpose, "user_id", user.ID, "err", err)
	}
}

// normalizeOTP: spasi diabaikan ("123 456" dari email tetap sah); selain itu harus 6 angka.
func normalizeOTP(raw string) (string, error) {
	code := strings.ReplaceAll(strings.TrimSpace(raw), " ", "")
	if len(code) != 6 || strings.Trim(code, "0123456789") != "" {
		return "", fmt.Errorf("%w: kode harus 6 angka", ErrValidation)
	}
	return code, nil
}

// newOTPCode: 6 angka acak dari crypto/rand (math/rand bisa ditebak).
func newOTPCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		panic(fmt.Sprintf("email: sumber acak gagal: %v", err))
	}
	return fmt.Sprintf("%06d", n.Int64())
}
