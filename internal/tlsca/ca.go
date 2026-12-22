// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package tlsca keeps the certificate authority of the HTTPS capture
// listener and issues a certificate for every host a client asks for. The
// CA lives in the data directory; its private key never leaves it. Leaf
// certificates are made in memory when a client asks for a host, and never
// written anywhere, so that no name a client sent becomes a file name.
package tlsca

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Names of the files of the CA in the data directory.
const (
	CertFile = "capture-ca.pem"
	KeyFile  = "capture-ca-key.pem"
)

// caValidity is how long a new CA is valid. A CA that clients were told to
// trust should not change often; when it expires, Skopos refuses to start
// until the files are removed.
const caValidity = 10 * 365 * 24 * time.Hour

// MaxNameBytes bounds the common name of a CA (ub-common-name in RFC 5280).
const MaxNameBytes = 64

// maxFileBytes bounds what is read of each file of the CA.
const maxFileBytes = 64 << 10

// CA is the certificate authority of the HTTPS capture listener.
type CA struct {
	cert *x509.Certificate
	key  crypto.Signer
}

// Load reads the CA from dir, or creates one there if neither of its files
// exists, with name as its common name. An empty name gives a neutral one
// with a part of the serial number. Every client of the HTTPS listener sees
// the name of the CA, which is why it does not name Skopos: a fixed name
// would let anyone search for instances. Both files get mode 0600. A file that other users can access is
// reported with a warning, as for the database: dir may be a mount point
// whose modes Skopos does not control. Load refuses a CA with only one of
// its files, with a key that does not belong to the certificate, or one
// that is not valid at now.
func Load(ctx context.Context, dir, name string, now time.Time, logger *slog.Logger) (*CA, error) {
	certPath, keyPath := filepath.Join(dir, CertFile), filepath.Join(dir, KeyFile)
	certPEM, certErr := readFile(certPath)
	keyPEM, keyErr := readFile(keyPath)
	switch {
	case errors.Is(certErr, fs.ErrNotExist) && errors.Is(keyErr, fs.ErrNotExist):
		ca, err := create(dir, name, now)
		if err != nil {
			return nil, fmt.Errorf("tls: create the CA: %w", err)
		}
		logger.LogAttrs(ctx, slog.LevelInfo, "created the CA of the HTTPS capture listener",
			slog.String("path", certPath), slog.String("sha256", ca.Fingerprint()))
		return ca, nil
	case certErr != nil:
		return nil, fmt.Errorf("tls: %s: %w; remove %s and %s to create a new CA", CertFile, certErr, CertFile, KeyFile)
	case keyErr != nil:
		return nil, fmt.Errorf("tls: %s: %w; remove %s and %s to create a new CA", KeyFile, keyErr, CertFile, KeyFile)
	}
	for _, p := range []string{certPath, keyPath} {
		if fi, err := os.Stat(p); err == nil && fi.Mode().Perm()&0o077 != 0 {
			logger.LogAttrs(ctx, slog.LevelWarn, "a file of the CA is accessible to other users; restrict it to mode 0600",
				slog.String("path", p), slog.String("mode", fi.Mode().Perm().String()))
		}
	}
	ca, err := parse(certPEM, keyPEM, now)
	if err != nil {
		return nil, fmt.Errorf("tls: %w; remove %s and %s to create a new CA", err, CertFile, KeyFile)
	}
	logger.LogAttrs(ctx, slog.LevelInfo, "loaded the CA of the HTTPS capture listener",
		slog.String("path", certPath), slog.String("sha256", ca.Fingerprint()))
	if name != "" && ca.cert.Subject.CommonName != name {
		logger.LogAttrs(ctx, slog.LevelWarn, "the CA keeps the name it was created with; remove its files to create one with the configured name",
			slog.String("path", certPath))
	}
	return ca, nil
}

// readFile reads at most maxFileBytes of a file of the CA.
func readFile(path string) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the configured data directory and a constant file name
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // read-only file, nothing to flush
	b, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxFileBytes {
		return nil, fmt.Errorf("larger than %d bytes", maxFileBytes)
	}
	return b, nil
}

// parse reads a CA from its PEM files and checks it.
func parse(certPEM, keyPEM []byte, now time.Time) (*CA, error) {
	cb, _ := pem.Decode(certPEM)
	if cb == nil || cb.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("%s holds no PEM certificate", CertFile)
	}
	cert, err := x509.ParseCertificate(cb.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", CertFile, err)
	}
	kb, _ := pem.Decode(keyPEM)
	if kb == nil || kb.Type != "PRIVATE KEY" {
		return nil, fmt.Errorf("%s holds no PEM private key in PKCS #8", KeyFile)
	}
	k, err := x509.ParsePKCS8PrivateKey(kb.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", KeyFile, err)
	}
	key, ok := k.(crypto.Signer)
	if !ok {
		return nil, fmt.Errorf("%s: the key cannot sign", KeyFile)
	}
	pub, ok := key.Public().(interface{ Equal(crypto.PublicKey) bool })
	switch {
	case !ok || !pub.Equal(cert.PublicKey):
		return nil, fmt.Errorf("the key in %s does not belong to the certificate in %s", KeyFile, CertFile)
	case !cert.IsCA || !cert.BasicConstraintsValid || cert.KeyUsage&x509.KeyUsageCertSign == 0:
		return nil, fmt.Errorf("the certificate in %s is not a CA", CertFile)
	case now.Before(cert.NotBefore) || !now.Before(cert.NotAfter):
		return nil, fmt.Errorf("the certificate in %s is valid from %s to %s only",
			CertFile, cert.NotBefore.UTC().Format(time.RFC3339), cert.NotAfter.UTC().Format(time.RFC3339))
	}
	return &CA{cert: cert, key: key}, nil
}

// create makes a new CA and writes it to dir, the key before the
// certificate, so that a crash leaves no certificate without its key.
func create(dir, name string, now time.Time) (*CA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := serialNumber()
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName(name, serial)},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(caValidity),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	if err := writeFile(dir, KeyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})); err != nil {
		return nil, err
	}
	if err := writeFile(dir, CertFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})); err != nil {
		return nil, err
	}
	return &CA{cert: cert, key: key}, nil
}

// commonName is name, or else a neutral name in which the serial number tells
// one CA from another in a trust store that holds several.
func commonName(name string, serial *big.Int) string {
	if name != "" {
		return name
	}
	return "Root CA " + serial.Text(16)[:8]
}

// writeFile writes b to name in dir with mode 0600. The file must not exist:
// a CA is never overwritten. The file is created exclusively instead of
// being renamed or linked into place, because the data directory may be a
// mount without hard links; a file cut short by a crash is refused by Load,
// which says how to start over.
func writeFile(dir, name string, b []byte) (err error) {
	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: the configured data directory and a constant file name
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(path)
		}
	}()
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// serialNumber returns a random positive serial number of 127 bits.
func serialNumber() (*big.Int, error) {
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	return n.Add(n, big.NewInt(1)), nil
}

// Certificate returns the certificate of the CA.
func (ca *CA) Certificate() *x509.Certificate {
	return ca.cert
}

// Fingerprint returns the SHA-256 of the certificate in DER, as hex pairs
// separated by colons, the form that browsers and openssl show.
func (ca *CA) Fingerprint() string {
	sum := sha256.Sum256(ca.cert.Raw)
	h := strings.ToUpper(hex.EncodeToString(sum[:]))
	var b bytes.Buffer
	for i := 0; i < len(h); i += 2 {
		if i > 0 {
			b.WriteByte(':')
		}
		b.WriteString(h[i : i+2])
	}
	return b.String()
}
