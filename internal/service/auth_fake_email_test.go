package service

import (
	"app-kita/internal/model"
	"context"
	"time"

	"gorm.io/gorm"
)

// Metode fakeAuthRepo untuk kode OTP email.

func (f *fakeAuthRepo) SetEmailVerified(_ context.Context, userID string, at time.Time) error {
	if u, ok := f.users[userID]; ok && u.EmailVerifiedAt == nil {
		t := at
		u.EmailVerifiedAt = &t
	}
	return nil
}

func (f *fakeAuthRepo) CreateEmailOTP(_ context.Context, otp *model.EmailOTP) error {
	c := *otp
	f.otps[otp.ID] = &c
	return nil
}

func (f *fakeAuthRepo) InvalidateEmailOTPs(_ context.Context, userID, purpose string, now time.Time) error {
	for _, o := range f.otps {
		if o.UserID == userID && o.Purpose == purpose && o.ConsumedAt == nil {
			t := now
			o.ConsumedAt = &t
		}
	}
	return nil
}

func (f *fakeAuthRepo) LatestEmailOTPForUpdate(_ context.Context, userID, purpose string) (*model.EmailOTP, error) {
	var latest *model.EmailOTP
	for _, o := range f.otps {
		if o.UserID == userID && o.Purpose == purpose && o.ConsumedAt == nil &&
			(latest == nil || o.CreatedAt.After(latest.CreatedAt)) {
			latest = o
		}
	}
	if latest == nil {
		return nil, gorm.ErrRecordNotFound
	}
	c := *latest
	return &c, nil
}

func (f *fakeAuthRepo) CountEmailOTPsSince(_ context.Context, userID, purpose string, since time.Time) (int64, error) {
	var n int64
	for _, o := range f.otps {
		if o.UserID == userID && o.Purpose == purpose && o.CreatedAt.After(since) {
			n++
		}
	}
	return n, nil
}

func (f *fakeAuthRepo) IncrementEmailOTPAttempts(_ context.Context, id string) error {
	f.otps[id].Attempts++
	return nil
}

func (f *fakeAuthRepo) ConsumeEmailOTP(_ context.Context, id string, now time.Time) error {
	if o := f.otps[id]; o.ConsumedAt == nil {
		t := now
		o.ConsumedAt = &t
	}
	return nil
}

func (f *fakeAuthRepo) DeleteEmailOTPsBefore(_ context.Context, before time.Time) (int64, error) {
	var n int64
	for id, o := range f.otps {
		if o.CreatedAt.Before(before) {
			delete(f.otps, id)
			n++
		}
	}
	return n, nil
}

func (f *fakeAuthRepo) CreateEmailMessage(_ context.Context, msg *model.EmailMessage) error {
	c := *msg
	f.emails = append(f.emails, &c)
	return nil
}
