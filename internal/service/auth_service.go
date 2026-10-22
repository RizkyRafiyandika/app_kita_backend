package service

import (
	"app-kita/internal/authn"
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
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

var (
	ErrEmailTaken         = errors.New("email sudah terdaftar")
	ErrInvalidCredentials = errors.New("email atau password salah")
	ErrTokenReused        = errors.New("refresh token sudah pernah dipakai, sesi dihentikan demi keamanan")
)

const (
	defaultRefreshTTL = 30 * 24 * time.Hour
	defaultBcryptCost = 12

	minPasswordChars = 8
	maxPasswordBytes = 72
	maxEmailLen      = 254
	maxDisplayName   = 100
)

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
	Me(ctx context.Context, p authn.Principal) (*model.User, error)
	CheckSession(ctx context.Context, sessionID string) error
	// ActivateDevice: "Pindahkan pengingat ke HP ini" (§12.4, §14.6). Device sesi ini jadi
	// satu-satunya device aktif akun; device lain dinonaktifkan dan sesinya dicabut.
	ActivateDevice(ctx context.Context, p authn.Principal) error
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

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), s.cfg.BcryptCost)
	if err != nil {
		return nil, err
	}

	user := &model.User{
		ID:           newID(),
		Email:        email,
		PasswordHash: string(hash),
		DisplayName:  displayName,
		CreatedAt:    s.cfg.Now(),
	}

	// Buat akun dan sesi pertama dalam satu transaksi: tidak boleh ada akun yang tercipta
	// tanpa token, karena klien akan retry register lalu mendapat "email sudah terdaftar".
	var resp *model.AuthResponse
	err = s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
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
	email := NormalizeEmail(req.Email)
	if email == "" || req.Password == "" {
		return nil, fmt.Errorf("%w: email dan password wajib diisi", ErrValidation)
	}

	user, err := s.repo.FindUserByEmail(ctx, email)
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
	return &model.AuthResponse{
		TokenPair:    s.tokenPair(access, accessExpiresAt, refresh, now),
		User:         user,
		DeviceActive: device.IsActive,
	}, nil
}

func (s *authService) ActivateDevice(ctx context.Context, p authn.Principal) error {
	now := s.cfg.Now()
	return s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
		others, err := tx.OtherActiveDevices(ctx, p.UserID, p.DeviceID)
		if err != nil {
			return err
		}
		for _, id := range others {
			// HP lama berhenti menerima push seketika, dan login-nya dicabut: refresh berikutnya
			// gagal, jadi app di HP itu tahu dia sudah dipindahkan.
			if err := tx.DetachDevice(ctx, id); err != nil {
				return err
			}
			if err := tx.RevokeDeviceSessions(ctx, id, model.RevokeReplaced, now); err != nil {
				return err
			}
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
			denied = authn.ErrTokenInvalid
			return nil
		case rt.UsedAt != nil:
			// Token sah hanya dipakai sekali. Muncul lagi = dua pihak memegangnya, dan server
			// tidak bisa tahu mana yang asli. Matikan sesinya; pemilik asli cukup login ulang.
			denied = ErrTokenReused
			slog.WarnContext(ctx, "auth: refresh token dipakai ulang, sesi dicabut", "session_id", session.ID)
			return tx.RevokeSession(ctx, session.ID, model.RevokeRefreshReuse, now)
		case session.DeviceID != deviceID:
			denied = authn.ErrTokenInvalid
			slog.WarnContext(ctx, "auth: refresh datang dari device lain, sesi dicabut", "session_id", session.ID, "device_id", deviceID)
			return tx.RevokeSession(ctx, session.ID, model.RevokeDeviceMismatch, now)
		case !now.Before(rt.ExpiresAt):
			denied = authn.ErrTokenInvalid
			return nil
		}

		if err := tx.MarkRefreshTokenUsed(ctx, rt.ID, now); err != nil {
			return err
		}
		if err := tx.CreateRefreshToken(ctx, &model.RefreshToken{
			ID:        newID(),
			SessionID: session.ID,
			TokenHash: hashToken(refresh),
			ExpiresAt: now.Add(s.cfg.RefreshTTL),
			CreatedAt: now,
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

func (s *authService) Logout(ctx context.Context, p authn.Principal) error {
	now := s.cfg.Now()
	return s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
		if err := tx.RevokeSession(ctx, p.SessionID, model.RevokeLogout, now); err != nil {
			return err
		}
		return tx.DetachDevice(ctx, p.DeviceID)
	})
}

func (s *authService) LogoutAll(ctx context.Context, p authn.Principal) error {
	now := s.cfg.Now()
	return s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
		if err := tx.RevokeUserSessions(ctx, p.UserID, model.RevokeLogoutAll, now); err != nil {
			return err
		}
		return tx.DetachUserDevices(ctx, p.UserID)
	})
}

func (s *authService) Me(ctx context.Context, p authn.Principal) (*model.User, error) {
	user, err := s.repo.FindUserByID(ctx, p.UserID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// Token sah tapi user hilang: perlakukan seperti sesi tidak berlaku.
		return nil, authn.ErrTokenInvalid
	}
	return user, err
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
		return authn.ErrTokenInvalid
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
