package service

import (
	"app-kita/internal/authn"
	"app-kita/internal/cache"
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

var (
	ErrEmailTaken         = errors.New("email sudah terdaftar")
	ErrUsernameTaken      = errors.New("username sudah dipakai")
	ErrInvalidCredentials = errors.New("email atau password salah")
	// ErrTokenReused: alias authn.ErrTokenReused supaya middleware juga bisa memetakannya ke
	// 401 token_reused untuk sesi yang sudah dicabut karena reuse.
	ErrTokenReused = authn.ErrTokenReused
	// ErrPasswordWrong: password lama salah saat ganti password.
	ErrPasswordWrong = errors.New("password lama salah")
)

const (
	defaultRefreshTTL = 30 * 24 * time.Hour
	defaultBcryptCost = 12

	// refreshGraceWindow: refresh token yang baru dirotasi boleh dikirim ulang dalam jangka ini
	// oleh device yang sama, SELAMA token anaknya belum pernah dipakai. Itu pola retry jaringan
	// (respons rotasi hilang di jalan), bukan pencurian: lihat Refresh dan auth.md §1.7.
	refreshGraceWindow = 30 * time.Second

	minPasswordChars = 8
	maxPasswordBytes = 72
	maxEmailLen      = 254
	maxDisplayName   = 100
	minUsernameChars = 3
	maxUsernameChars = 30
)

// usernamePattern: huruf kecil/besar, angka, titik, garis bawah, strip. 3–30 karakter.
// Tidak boleh berbentuk email supaya tidak rancu dengan identifier email saat login.
var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{3,30}$`)

type AuthConfig struct {
	RefreshTTL time.Duration // dihitung ulang tiap rotasi: sesi mati kalau tidak dipakai selama ini
	BcryptCost int
	Now        func() time.Time // disuntikkan supaya kedaluwarsa bisa dites tanpa menunggu
}

type AuthService interface {
	// rawDeviceID berasal dari header X-Device-ID, bukan dari body.
	Register(ctx context.Context, rawDeviceID string, req *model.RegisterRequest) (*model.AuthResponse, error)
	Login(ctx context.Context, rawDeviceID string, req *model.LoginRequest) (*model.AuthResponse, error)
	Refresh(ctx context.Context, rawDeviceID string, req *model.RefreshRequest) (*model.TokenPair, error)
	Logout(ctx context.Context, p authn.Principal) error
	LogoutAll(ctx context.Context, p authn.Principal) error
	Me(ctx context.Context, p authn.Principal) (*model.MeResponse, error)
	CheckSession(ctx context.Context, sessionID string) error
	ActivateDevice(ctx context.Context, p authn.Principal) error
	ChangePassword(ctx context.Context, p authn.Principal, req *model.ChangePasswordRequest) error
}

type authService struct {
	repo   repository.AuthRepository
	issuer authn.Issuer
	cfg    AuthConfig

	dummyHash []byte
}

func NewAuthService(repo repository.AuthRepository, issuer authn.Issuer, cfg AuthConfig) AuthService {
	if cfg.RefreshTTL <= 0 {
		cfg.RefreshTTL = defaultRefreshTTL
	}
	if cfg.BcryptCost == 0 {
		cfg.BcryptCost = defaultBcryptCost
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}

	dummy, err := bcrypt.GenerateFromPassword([]byte("app-kita-dummy-password"), cfg.BcryptCost)
	if err != nil {
		panic(fmt.Sprintf("auth: bcrypt cost %d tidak valid: %v", cfg.BcryptCost, err))
	}

	return &authService{repo: repo, issuer: issuer, cfg: cfg, dummyHash: dummy}
}

func (s *authService) Register(ctx context.Context, rawDeviceID string, req *model.RegisterRequest) (*model.AuthResponse, error) {
	email, err := validateEmail(req.Email)
	if err != nil {
		return nil, err
	}
	if err := validatePassword(req.Password); err != nil {
		return nil, err
	}
	deviceID, err := parseDeviceID(rawDeviceID)
	if err != nil {
		return nil, err
	}
	displayName := strings.TrimSpace(req.DisplayName)
	if utf8.RuneCountInString(displayName) > maxDisplayName {
		return nil, fmt.Errorf("%w: display_name maksimal %d karakter", ErrValidation, maxDisplayName)
	}

	// Username opsional. Kalau diisi, divalidasi dan disimpan; kalau kosong, NULL.
	username, err := validateOptionalUsername(req.Username)
	if err != nil {
		return nil, err
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), s.cfg.BcryptCost)
	if err != nil {
		return nil, err
	}

	user := &model.User{
		ID:           newID(),
		Email:        email,
		Username:     username,
		PasswordHash: string(hash),
		DisplayName:  displayName,
		CreatedAt:    s.cfg.Now(),
	}

	// Buat akun dan sesi pertama dalam satu transaksi: tidak boleh ada akun yang tercipta
	// tanpa token, karena klien akan retry register lalu mendapat "email sudah terdaftar".
	var resp *model.AuthResponse
	err = s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
		// Cek username lebih dulu supaya bisa membedakan "username dipakai" dari "email terdaftar".
		// Unique index tetap jadi penjaga akhir kalau ada race.
		if username != nil {
			if _, e := tx.FindUserByIdentifier(ctx, *username); e == nil {
				return ErrUsernameTaken
			} else if !errors.Is(e, gorm.ErrRecordNotFound) {
				return e
			}
		}
		if err := tx.CreateUser(ctx, user); err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return ErrEmailTaken
			}
			return err
		}
		var txErr error
		resp, txErr = s.openSession(ctx, tx, user, deviceID, req.AppVersion)
		return txErr
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (s *authService) Login(ctx context.Context, rawDeviceID string, req *model.LoginRequest) (*model.AuthResponse, error) {
	deviceID, err := parseDeviceID(rawDeviceID)
	if err != nil {
		return nil, err
	}
	// Aturan format password sengaja tidak dicek di sini: login cukup cocok atau tidak cocok.
	// Identifier bisa email atau username. Kalau tampak seperti email, normalisasi lowercase
	// supaya cocok dengan penyimpanan; username dibiarkan apa adanya (pencarian lower() di DB).
	identifier := strings.TrimSpace(req.LoginIdentifier())
	if identifier == "" || req.Password == "" {
		return nil, fmt.Errorf("%w: email/username dan password wajib diisi", ErrValidation)
	}
	if strings.Contains(identifier, "@") {
		identifier = NormalizeEmail(identifier)
	}

	user, err := s.repo.FindUserByIdentifier(ctx, identifier)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		_ = bcrypt.CompareHashAndPassword(s.dummyHash, []byte(req.Password))
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.Password)) != nil {
		return nil, ErrInvalidCredentials
	}

	var resp *model.AuthResponse
	err = s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
		var txErr error
		resp, txErr = s.openSession(ctx, tx, user, deviceID, req.AppVersion)
		return txErr
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// openSession mengikat device ke user, mencabut sesi lama di device itu, lalu menerbitkan
// sesi + pasangan token baru. Wajib dipanggil di dalam transaksi.
//
// Satu perangkat aktif per akun (§12.4): kalau akun ini sudah aktif di HP lain, login di HP ini
// tetap berhasil, tapi device-nya tidak aktif (tidak menerima push, tidak boleh sync) sampai
// pengguna memilih "Pindahkan pengingat ke HP ini" (ActivateDevice). Dua HP yang sama-sama
// berbunyi bukan bug sinkronisasi, tapi risiko obat terminum dua kali.
func (s *authService) openSession(ctx context.Context, tx repository.AuthRepository, user *model.User, deviceID, appVersion string) (*model.AuthResponse, error) {
	now := s.cfg.Now()

	others, err := tx.OtherActiveDevices(ctx, user.ID, deviceID)
	if err != nil {
		return nil, err
	}
	device := &model.Device{
		ID:         deviceID,
		UserID:     user.ID,
		AppVersion: appVersionOrDefault(appVersion),
		IsActive:   len(others) == 0,
		LastSeenAt: now,
	}
	if err := tx.AttachDevice(ctx, device); err != nil {
		return nil, err
	}
	// Satu instalasi = satu akun. Termasuk kasus HP dipinjam: sesi pemilik lama ikut dicabut.
	if err := tx.RevokeDeviceSessions(ctx, deviceID, model.RevokeReplaced, now); err != nil {
		return nil, err
	}

	refresh := newToken()
	session := &model.Session{
		ID:         newID(),
		UserID:     user.ID,
		DeviceID:   deviceID,
		CreatedAt:  now,
		LastUsedAt: now,
	}
	if err := tx.CreateSession(ctx, session); err != nil {
		return nil, err
	}
	if err := tx.CreateRefreshToken(ctx, &model.RefreshToken{
		ID:        newID(),
		SessionID: session.ID,
		TokenHash: hashToken(refresh),
		ExpiresAt: now.Add(s.cfg.RefreshTTL),
		CreatedAt: now,
	}); err != nil {
		return nil, err
	}

	access, accessExpiresAt, err := s.issuer.Issue(principalOf(session), now)
	if err != nil {
		return nil, err
	}
	resp := &model.AuthResponse{
		TokenPair:    s.tokenPair(access, accessExpiresAt, refresh, now),
		User:         user,
		DeviceActive: device.IsActive,
	}
	if !device.IsActive {
		if resp.ActiveDevice, err = activeDeviceInfo(ctx, tx, others); err != nil {
			return nil, err
		}
	}
	return resp, nil
}

// activeDeviceInfo: nama & waktu terakhir terlihat dari HP aktif lain (yang paling baru dilihat).
func activeDeviceInfo(ctx context.Context, repo repository.AuthRepository, deviceIDs []string) (*model.ActiveDeviceInfo, error) {
	d, err := latestDevice(ctx, repo, deviceIDs)
	if err != nil || d == nil {
		return nil, err
	}
	seen := d.LastSeenAt
	return &model.ActiveDeviceInfo{DeviceName: d.DeviceName, LastSeenAt: &seen}, nil
}

// latestDevice: device dengan last_seen_at terbaru dari daftar id (normalnya hanya satu).
func latestDevice(ctx context.Context, repo repository.AuthRepository, ids []string) (*model.Device, error) {
	var latest *model.Device
	for _, id := range ids {
		d, err := repo.FindDeviceByID(ctx, id)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if latest == nil || d.LastSeenAt.After(latest.LastSeenAt) {
			latest = d
		}
	}
	return latest, nil
}

func (s *authService) ActivateDevice(ctx context.Context, p authn.Principal) error {
	return s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
		others, err := tx.OtherActiveDevices(ctx, p.UserID, p.DeviceID)
		if err != nil {
			return err
		}
		// Dulu endpoint ini menendang HP lama tanpa bertanya; app versi lama memanggilnya otomatis
		// tiap dibuka. Sekarang pindah wajib disetujui HP lama (DeviceTransferService).
		if len(others) > 0 {
			return ErrTransferRequired
		}
		return tx.SetDeviceActive(ctx, p.DeviceID)
	})
}

func (s *authService) Refresh(ctx context.Context, rawDeviceID string, req *model.RefreshRequest) (*model.TokenPair, error) {
	plain := strings.TrimSpace(req.RefreshToken)
	if plain == "" {
		return nil, fmt.Errorf("%w: refresh_token wajib diisi", ErrValidation)
	}
	deviceID, err := parseDeviceID(rawDeviceID)
	if err != nil {
		return nil, err
	}

	now := s.cfg.Now()
	refresh := newToken()

	// denied diisi saat refresh ditolak. Transaksinya tetap commit (fn mengembalikan nil)
	// supaya pencabutan sesi karena reuse / device lain benar-benar tersimpan.
	var (
		pair   model.TokenPair
		denied error
	)
	err = s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
		rt, err := tx.FindRefreshTokenForUpdate(ctx, hashToken(plain))
		if errors.Is(err, gorm.ErrRecordNotFound) {
			denied = authn.ErrTokenInvalid
			return nil
		}
		if err != nil {
			return err
		}

		session, err := tx.FindSessionForUpdate(ctx, rt.SessionID)
		if err != nil {
			return err
		}

		switch {
		case session.RevokedAt != nil:
			// Alasan pencabutan diteruskan ke klien: HP yang dipindahkan menampilkan "akunmu
			// dipindahkan ke HP lain", bukan sekadar "silakan login ulang".
			denied = revokedError(session.RevokeReason)
			return nil
		case rt.UsedAt != nil:
			retry, err := s.isNetworkRetry(ctx, tx, rt, session, deviceID, now)
			if err != nil {
				return err
			}
			if retry {
				break // lanjut menerbitkan pasangan baru di bawah
			}
			// Token sah hanya dipakai sekali. Muncul lagi = dua pihak memegangnya, dan server
			// tidak bisa tahu mana yang asli. Matikan sesinya; pemilik asli cukup login ulang.
			denied = ErrTokenReused
			slog.WarnContext(ctx, "auth: refresh token dipakai ulang, sesi dicabut", "session_id", session.ID)
			cache.InvalidateSessionUser(ctx, session.UserID)
			return tx.RevokeSession(ctx, session.ID, model.RevokeRefreshReuse, now)
		case session.DeviceID != deviceID:
			denied = authn.ErrTokenInvalid
			slog.WarnContext(ctx, "auth: refresh datang dari device lain, sesi dicabut", "session_id", session.ID, "device_id", deviceID)
			cache.InvalidateSessionUser(ctx, session.UserID)
			return tx.RevokeSession(ctx, session.ID, model.RevokeDeviceMismatch, now)
		case !now.Before(rt.ExpiresAt):
			denied = authn.ErrTokenInvalid
			return nil
		}

		if rt.UsedAt == nil {
			if err := tx.MarkRefreshTokenUsed(ctx, rt.ID, now); err != nil {
				return err
			}
		}
		parentID := rt.ID
		if err := tx.CreateRefreshToken(ctx, &model.RefreshToken{
			ID:        newID(),
			SessionID: session.ID,
			TokenHash: hashToken(refresh),
			ExpiresAt: now.Add(s.cfg.RefreshTTL),
			CreatedAt: now,
			ParentID:  &parentID,
		}); err != nil {
			return err
		}
		if err := tx.TouchSession(ctx, session.ID, now); err != nil {
			return err
		}

		// Access token lama tetap sah sampai exp-nya (maks. 15 menit): JWT tidak bisa ditarik.
		access, accessExpiresAt, err := s.issuer.Issue(principalOf(session), now)
		if err != nil {
			return err
		}
		pair = s.tokenPair(access, accessExpiresAt, refresh, now)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if denied != nil {
		return nil, denied
	}
	return &pair, nil
}

// isNetworkRetry: refresh token yang sudah dipakai, dikirim lagi oleh device yang SAMA dalam
// refreshGraceWindow, dan anak hasil rotasinya belum pernah dipakai = respons rotasi sebelumnya
// hilang di jalan (sinyal putus tepat setelah server menjawab). Tanpa ini pengguna dipaksa login
// ulang karena jaringan, padahal tidak ada yang dicuri.
//
// Kenapa aman: pencuri token tidak lolos lewat sini, karena (1) device_id harus sama, (2) hanya
// 30 detik sejak rotasi, dan (3) anak yang belum dipakai dimatikan, jadi tidak pernah ada dua
// token hidup sekaligus. Kalau anak itu ternyata dipegang pihak lain dan muncul belakangan, ia
// terdeteksi sebagai reuse seperti biasa. Kalau anaknya SUDAH dipakai, ini reuse sungguhan.
func (s *authService) isNetworkRetry(ctx context.Context, tx repository.AuthRepository, rt *model.RefreshToken, session *model.Session, deviceID string, now time.Time) (bool, error) {
	if session.DeviceID != deviceID || now.Sub(*rt.UsedAt) >= refreshGraceWindow || !now.Before(rt.ExpiresAt) {
		return false, nil
	}
	child, err := tx.FindUnusedChild(ctx, rt.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := tx.MarkRefreshTokenUsed(ctx, child.ID, now); err != nil {
		return false, err
	}
	slog.InfoContext(ctx, "auth: refresh diulang dalam grace window, token anak diganti", "session_id", session.ID)
	return true, nil
}

// revokedError memetakan alasan pencabutan sesi ke error yang dikenal klien (kode 401).
func revokedError(reason *string) error {
	if reason == nil {
		return authn.ErrTokenInvalid
	}
	switch *reason {
	case model.RevokeMoved:
		return authn.ErrSessionMoved
	case model.RevokePasswordChanged, model.RevokePasswordReset:
		return authn.ErrSessionPasswordChanged
	case model.RevokeRefreshReuse:
		return ErrTokenReused
	}
	return authn.ErrTokenInvalid
}

func (s *authService) Logout(ctx context.Context, p authn.Principal) error {
	now := s.cfg.Now()
	err := s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
		if err := tx.RevokeSession(ctx, p.SessionID, model.RevokeLogout, now); err != nil {
			return err
		}
		return tx.DetachDevice(ctx, p.DeviceID)
	})
	if err == nil {
		cache.InvalidateSessionUser(ctx, p.UserID)
	}
	return err
}

func (s *authService) LogoutAll(ctx context.Context, p authn.Principal) error {
	now := s.cfg.Now()
	err := s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
		if err := tx.RevokeUserSessions(ctx, p.UserID, model.RevokeLogoutAll, now); err != nil {
			return err
		}
		return tx.DetachUserDevices(ctx, p.UserID)
	})
	if err == nil {
		cache.InvalidateSessionUser(ctx, p.UserID)
	}
	return err
}

func (s *authService) Me(ctx context.Context, p authn.Principal) (*model.MeResponse, error) {
	user, err := s.repo.FindUserByID(ctx, p.UserID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// Token sah tapi user hilang: perlakukan seperti sesi tidak berlaku.
		return nil, authn.ErrTokenInvalid
	}
	if err != nil {
		return nil, err
	}
	resp := &model.MeResponse{User: user}
	device, err := s.repo.FindDeviceByID(ctx, p.DeviceID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	resp.DeviceActive = device != nil && device.IsActive && device.UserID == user.ID
	if !resp.DeviceActive {
		others, err := s.repo.OtherActiveDevices(ctx, user.ID, p.DeviceID)
		if err != nil {
			return nil, err
		}
		if resp.ActiveDevice, err = activeDeviceInfo(ctx, s.repo, others); err != nil {
			return nil, err
		}
	}
	return resp, nil
}

// ChangePassword mengganti password lalu mencabut semua sesi LAIN (sesi ini tetap). Hanya boleh
// dari HP yang aktif, atau kalau akun belum aktif di HP mana pun: kalau tidak, orang yang tahu
// password bisa login di HP lain lalu mengganti password untuk menendang HP Patient, melewati
// persetujuan pindah HP.
func (s *authService) ChangePassword(ctx context.Context, p authn.Principal, req *model.ChangePasswordRequest) error {
	if req.CurrentPassword == "" {
		return fmt.Errorf("%w: current_password wajib diisi", ErrValidation)
	}
	if err := validatePassword(req.NewPassword); err != nil {
		return err
	}
	user, err := s.repo.FindUserByID(ctx, p.UserID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return authn.ErrTokenInvalid
	}
	if err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.CurrentPassword)) != nil {
		return ErrPasswordWrong
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), s.cfg.BcryptCost)
	if err != nil {
		return err
	}

	now := s.cfg.Now()
	return s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
		others, err := tx.OtherActiveDevices(ctx, p.UserID, p.DeviceID)
		if err != nil {
			return err
		}
		if len(others) > 0 {
			return ErrTransferRequired
		}
		if err := tx.UpdatePasswordHash(ctx, p.UserID, string(hash)); err != nil {
			return err
		}
		deviceIDs, err := tx.OtherSessionDeviceIDs(ctx, p.UserID, p.SessionID)
		if err != nil {
			return err
		}
		if err := tx.RevokeOtherUserSessions(ctx, p.UserID, p.SessionID, model.RevokePasswordChanged, now); err != nil {
			return err
		}
		cache.InvalidateSessionUser(ctx, p.UserID)
		// HP yang sesinya dicabut tidak boleh lagi menerima push.
		for _, id := range deviceIDs {
			if id == p.DeviceID {
				continue
			}
			if err := tx.DetachDevice(ctx, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// CheckSession memastikan sesi di balik access token belum dicabut. JWT tetap sah sampai
// kedaluwarsa walaupun sesinya sudah logout, jadi route yang mengubah data sensitif memanggil
// ini (satu lookup primary key) supaya pencabutan berlaku seketika di route itu.
func (s *authService) CheckSession(ctx context.Context, sessionID string) error {
	session, err := s.repo.FindSessionByID(ctx, sessionID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return authn.ErrTokenInvalid
	}
	if err != nil {
		return err
	}
	if session.RevokedAt != nil {
		return revokedError(session.RevokeReason)
	}
	return nil
}

func (s *authService) tokenPair(access string, accessExpiresAt time.Time, refresh string, now time.Time) model.TokenPair {
	return model.TokenPair{
		TokenType:        "Bearer",
		AccessToken:      access,
		AccessExpiresAt:  accessExpiresAt,
		ExpiresIn:        int(accessExpiresAt.Sub(now) / time.Second),
		RefreshToken:     refresh,
		RefreshExpiresAt: now.Add(s.cfg.RefreshTTL),
	}
}

func principalOf(session *model.Session) authn.Principal {
	return authn.Principal{UserID: session.UserID, SessionID: session.ID, DeviceID: session.DeviceID}
}

// NormalizeEmail dipakai juga oleh rate limiter login, supaya "Budi@X.com" dan "budi@x.com"
// berbagi jatah percobaan yang sama.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func validateEmail(raw string) (string, error) {
	email := NormalizeEmail(raw)
	addr, err := mail.ParseAddress(email)
	// addr.Address != email menolak bentuk "Budi <budi@x.com>".
	if err != nil || addr.Address != email || len(email) > maxEmailLen {
		return "", fmt.Errorf("%w: format email tidak valid", ErrValidation)
	}
	return email, nil
}

// validateOptionalUsername: kosong → NULL (sah). Kalau diisi: 3–30 karakter [A-Za-z0-9._-],
// dan tidak boleh berbentuk email supaya login tidak rancu antara email vs username.
func validateOptionalUsername(raw string) (*string, error) {
	u := strings.TrimSpace(raw)
	if u == "" {
		return nil, nil
	}
	if strings.Contains(u, "@") {
		return nil, fmt.Errorf("%w: username tidak boleh mengandung '@'", ErrValidation)
	}
	if !usernamePattern.MatchString(u) {
		return nil, fmt.Errorf("%w: username %d–%d karakter, hanya huruf, angka, titik, garis bawah, atau strip",
			ErrValidation, minUsernameChars, maxUsernameChars)
	}
	return &u, nil
}

func validatePassword(password string) error {
	if utf8.RuneCountInString(password) < minPasswordChars {
		return fmt.Errorf("%w: password minimal %d karakter", ErrValidation, minPasswordChars)
	}
	if len(password) > maxPasswordBytes {
		return fmt.Errorf("%w: password maksimal %d byte", ErrValidation, maxPasswordBytes)
	}
	return nil
}

// parseDeviceID tetap memvalidasi walaupun middleware.RequireDeviceID sudah memeriksanya di
// HTTP: service tidak boleh bergantung pada pemanggilnya untuk menjaga aturan datanya sendiri.
func parseDeviceID(raw string) (string, error) {
	id, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("%w: device_id harus UUID", ErrValidation)
	}
	return id.String(), nil
}

// newToken menghasilkan refresh token: 32 byte (256 bit) acak dari crypto/rand, di-encode
// base64url (43 karakter). Token tidak berisi informasi apa pun; maknanya ada di refresh_tokens.
func newToken() string {
	b := make([]byte, 32)
	rand.Read(b) // sejak Go 1.24 tidak pernah mengembalikan error; kalau sumber acak OS gagal, program crash
	return base64.RawURLEncoding.EncodeToString(b)
}

// hashToken memakai SHA-256, bukan bcrypt: token 256 bit acak mustahil di-brute force, dan hash
// harus deterministik supaya bisa dicari lewat index (bcrypt memakai salt acak).
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newID() string {
	return uuid.Must(uuid.NewV7()).String()
}
