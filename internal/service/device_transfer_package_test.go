package service

import (
	"app-kita/internal/model"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"testing"
	"time"
)

// Data obat ikut pindah HP: server hanya menitipkan kunci publik HP baru dan ciphertext dari HP
// lama, tidak pernah bisa membacanya (P4).

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func fakeKey(seed byte) string { return b64(bytes.Repeat([]byte{seed}, 91)) } // panjang P-256 SPKI

// fakePackage: amplop berbentuk sah seperti TransferCrypto.seal, total n byte. Isinya bukan
// ciphertext sungguhan; server memang tidak bisa membedakannya.
func fakePackage(n int) []byte {
	sender := bytes.Repeat([]byte{7}, 91)
	p := binary.BigEndian.AppendUint16([]byte(packageMagic), uint16(len(sender)))
	p = append(p, sender...)
	if n < len(p)+packageIVBytes+packageTagBytes {
		panic("fakePackage: n lebih kecil dari amplop minimum")
	}
	return append(p, make([]byte, n-len(p))...)
}

func TestTransfer_PublicKeyStoredAndReplacedOnRepeat(t *testing.T) {
	e := newTransferEnv(t)
	k1, k2 := fakeKey(1), fakeKey(2)

	v, created, err := e.tr.Request(ctx, e.pB(t), k1)
	if err != nil || !created || v.PublicKey == nil || *v.PublicKey != k1 {
		t.Fatalf("Request = %+v, created=%v, err=%v", v, created, err)
	}
	// App HP baru dipasang ulang: kunci lama hilang, minta lagi dengan kunci baru.
	again, created, err := e.tr.Request(ctx, e.pB(t), k2)
	if err != nil || created || again.ID != v.ID || again.PublicKey == nil || *again.PublicKey != k2 {
		t.Fatalf("ulang = %+v, created=%v, err=%v", again, created, err)
	}
	// Tanpa kunci (app versi lama) tidak menghapus kunci yang ada.
	same, _, err := e.tr.Request(ctx, e.pB(t), "")
	if err != nil || same.PublicKey == nil || *same.PublicKey != k2 {
		t.Fatalf("tanpa kunci = %+v, err=%v", same, err)
	}
	// HP lama melihat kunci yang sama untuk mengunci datanya.
	in, err := e.tr.Incoming(ctx, e.pA(t))
	if err != nil || in == nil || in.PublicKey == nil || *in.PublicKey != k2 || in.HasPackage {
		t.Fatalf("Incoming = %+v, err=%v", in, err)
	}
}

func TestTransfer_PublicKeyValidation(t *testing.T) {
	e := newTransferEnv(t)
	for name, key := range map[string]string{
		"bukan base64":    "bukan-base64!!",
		"terlalu pendek":  b64(make([]byte, 31)),
		"terlalu panjang": b64(make([]byte, 201)),
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := e.tr.Request(ctx, e.pB(t), key)
			assertErr(t, err, ErrValidation)
		})
	}
	if len(e.repo.transfers) != 0 {
		t.Fatalf("kunci tidak sah tidak boleh membuat permintaan, ada %d", len(e.repo.transfers))
	}
}

func TestTransfer_ApproveWithPackage_OnlyTargetCanFetchUntilAck(t *testing.T) {
	e := newTransferEnv(t)
	v, _, err := e.tr.Request(ctx, e.pB(t), fakeKey(1))
	if err != nil {
		t.Fatal(err)
	}
	payload := fakePackage(300)

	done, err := e.tr.Approve(ctx, e.pA(t), v.ID, b64(payload))
	if err != nil || done.Status != model.TransferCompleted || !done.HasPackage {
		t.Fatalf("Approve = %+v, err=%v", done, err)
	}
	e.assertMoved(t)

	// HP asal (dan HP lain) tidak boleh mengambil: 404 seperti aksi transfer lain.
	_, err = e.tr.Package(ctx, e.pA(t), v.ID)
	assertErr(t, err, ErrTransferNotFound)
	assertErr(t, e.tr.AckPackage(ctx, e.pA(t), v.ID), ErrTransferNotFound)

	// HP tujuan boleh mengambil berulang (respons bisa hilang di jalan) sampai konfirmasi.
	for i := 0; i < 2; i++ {
		got, err := e.tr.Package(ctx, e.pB(t), v.ID)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("Package #%d = %q, err=%v", i, got, err)
		}
	}
	if err := e.tr.AckPackage(ctx, e.pB(t), v.ID); err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if err := e.tr.AckPackage(ctx, e.pB(t), v.ID); err != nil {
		t.Fatalf("Ack kedua harus idempoten: %v", err)
	}
	_, err = e.tr.Package(ctx, e.pB(t), v.ID)
	assertErr(t, err, ErrPackageNotFound)
	if got, err := e.tr.Get(ctx, e.pB(t), v.ID); err != nil || got.HasPackage {
		t.Fatalf("setelah ack has_package harus false: %+v, %v", got, err)
	}
}

func TestTransfer_BadPackage_TransferStaysPending(t *testing.T) {
	e := newTransferEnv(t)
	v, _, err := e.tr.Request(ctx, e.pB(t), fakeKey(1))
	if err != nil {
		t.Fatal(err)
	}

	_, err = e.tr.Approve(ctx, e.pA(t), v.ID, b64(make([]byte, maxTransferPackage+1)))
	assertErr(t, err, ErrPackageTooLarge)
	_, err = e.tr.Approve(ctx, e.pA(t), v.ID, "bukan base64!!")
	assertErr(t, err, ErrValidation)

	if st := e.repo.transfers[v.ID].Status; st != model.TransferPending {
		t.Fatalf("paket ditolak = transfer tetap pending supaya HP lama bisa mencoba lagi, dapat %s", st)
	}
	if len(e.repo.packages) != 0 || !e.repo.devices[phoneA].IsActive {
		t.Fatal("paket ditolak tidak boleh menyimpan apa pun / memindahkan akun")
	}

	// Tepat di batas masih diterima.
	if _, err := e.tr.Approve(ctx, e.pA(t), v.ID, b64(fakePackage(maxTransferPackage))); err != nil {
		t.Fatalf("paket tepat 2 MiB harus diterima: %v", err)
	}
}

func TestTransfer_PackageEnvelopeValidation(t *testing.T) {
	minimum := len(packageMagic) + 2 + 91 + packageIVBytes + packageTagBytes
	withKeyLen := func(n uint16) []byte {
		p := fakePackage(200)
		binary.BigEndian.PutUint16(p[len(packageMagic):], n)
		return p
	}
	for name, pkg := range map[string][]byte{
		"format lama AKT1":       append([]byte("AKT1"), fakePackage(200)[len(packageMagic):]...),
		"hanya magic":            []byte(packageMagic),
		"kunci pengirim pendek":  withKeyLen(minPublicKeyBytes - 1),
		"kunci pengirim panjang": withKeyLen(maxPublicKeyBytes + 1),
		"tag GCM terpotong":      fakePackage(minimum)[:minimum-1],
	} {
		t.Run(name, func(t *testing.T) {
			e := newTransferEnv(t)
			v, _, err := e.tr.Request(ctx, e.pB(t), fakeKey(1))
			if err != nil {
				t.Fatal(err)
			}
			_, err = e.tr.Approve(ctx, e.pA(t), v.ID, b64(pkg))
			assertErr(t, err, ErrValidation)
			if st := e.repo.transfers[v.ID].Status; st != model.TransferPending || len(e.repo.packages) != 0 {
				t.Fatalf("paket cacat = transfer tetap pending tanpa titipan, dapat %s / %d paket", st, len(e.repo.packages))
			}
		})
	}

	// Amplop minimum (ciphertext kosong + tag) tetap sah.
	e := newTransferEnv(t)
	v, _, err := e.tr.Request(ctx, e.pB(t), fakeKey(1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.tr.Approve(ctx, e.pA(t), v.ID, b64(fakePackage(minimum))); err != nil {
		t.Fatalf("amplop minimum harus diterima: %v", err)
	}
}

func TestTransfer_NoPackage_WhenPendingOrAutoApproved(t *testing.T) {
	e := newTransferEnv(t)
	v, _, err := e.tr.Request(ctx, e.pB(t), fakeKey(1))
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.tr.Package(ctx, e.pB(t), v.ID)
	assertErr(t, err, ErrPackageNotFound)

	// HP lama tidak menjawab: disetujui otomatis tanpa data (tidak ada yang bisa mengunci).
	e.clock.Advance(25 * time.Hour)
	if n, err := e.tr.AutoApproveDue(ctx); err != nil || n != 1 {
		t.Fatalf("AutoApproveDue = %d, %v", n, err)
	}
	_, err = e.tr.Package(ctx, e.pB(t), v.ID)
	assertErr(t, err, ErrPackageNotFound)
}

func TestTransfer_PurgeExpiredPackages(t *testing.T) {
	e := newTransferEnv(t)
	v, _, err := e.tr.Request(ctx, e.pB(t), fakeKey(1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.tr.Approve(ctx, e.pA(t), v.ID, b64(fakePackage(200))); err != nil {
		t.Fatal(err)
	}

	e.clock.Advance(6 * 24 * time.Hour)
	if n, err := e.tr.PurgeExpiredPackages(ctx); err != nil || n != 0 {
		t.Fatalf("belum 7 hari: purge = %d, %v", n, err)
	}
	e.clock.Advance(24*time.Hour + time.Minute)
	if n, err := e.tr.PurgeExpiredPackages(ctx); err != nil || n != 1 {
		t.Fatalf("lewat 7 hari: purge = %d, %v", n, err)
	}
	_, err = e.tr.Package(ctx, e.pB(t), v.ID)
	assertErr(t, err, ErrPackageNotFound)
}
