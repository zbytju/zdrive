package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"
)

const (
	headerTimestamp = "X-ZDrive-TS"
	headerNonce     = "X-ZDrive-Nonce"
	headerSignature = "X-ZDrive-Sig"
	headerEncScheme = "X-ZDrive-Enc"
	encSchemeValue  = "aes-256-gcm-v1"

	maxClockSkewSeconds = 60
	nonceTTLSeconds     = 120
	gcmNonceSize        = 12
)

var (
	ErrAuthFailed = errors.New("authentication failed")
	ErrDecrypt    = errors.New("decryption failed")
)

type CryptoChannel struct {
	authKey []byte
	encKey  []byte
	aead    cipher.AEAD

	nonceMu sync.Mutex
	nonces  map[string]int64
}

func NewCryptoChannel(masterKey []byte) (*CryptoChannel, error) {
	if len(masterKey) != 32 {
		return nil, errors.New("master key must be 32 bytes")
	}
	authKey := deriveSubkey(masterKey, "zdrive-auth-v1")
	encKey := deriveSubkey(masterKey, "zdrive-enc-v1")

	block, err := aes.NewCipher(encKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &CryptoChannel{
		authKey: authKey,
		encKey:  encKey,
		aead:    aead,
		nonces:  make(map[string]int64),
	}, nil
}

func deriveSubkey(masterKey []byte, label string) []byte {
	mac := hmac.New(sha256.New, masterKey)
	_, _ = mac.Write([]byte(label))
	return mac.Sum(nil)
}

func (c *CryptoChannel) computeSignature(method, urlPath, ts, nonce string, rawBody []byte) []byte {
	bodySum := sha256.Sum256(rawBody)
	bodyHex := hex.EncodeToString(bodySum[:])
	msg := method + "\n" + urlPath + "\n" + ts + "\n" + nonce + "\n" + bodyHex

	mac := hmac.New(sha256.New, c.authKey)
	_, _ = mac.Write([]byte(msg))
	return mac.Sum(nil)
}

func buildAAD(kind, method, urlPath, ts, nonce string) []byte {
	return []byte(kind + "\n" + method + "\n" + urlPath + "\n" + ts + "\n" + nonce)
}

func (c *CryptoChannel) VerifyRequest(method, urlPath, tsStr, nonce, sigHex string, rawBody []byte, now time.Time) error {
	if tsStr == "" || len(nonce) != 32 || len(sigHex) != 64 {
		return ErrAuthFailed
	}
	if _, err := hex.DecodeString(nonce); err != nil {
		return ErrAuthFailed
	}
	providedSig, err := hex.DecodeString(sigHex)
	if err != nil {
		return ErrAuthFailed
	}

	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return ErrAuthFailed
	}
	nowUnix := now.Unix()
	diff := nowUnix - ts
	if diff < -maxClockSkewSeconds || diff > maxClockSkewSeconds {
		return ErrAuthFailed
	}

	expectedSig := c.computeSignature(method, urlPath, tsStr, nonce, rawBody)
	if !hmac.Equal(providedSig, expectedSig) {
		return ErrAuthFailed
	}

	// Anti-replay nonce check (only record after valid signature to avoid memory exhaustion by unauthenticated traffic)
	c.nonceMu.Lock()
	defer c.nonceMu.Unlock()

	if _, seen := c.nonces[nonce]; seen {
		return ErrAuthFailed
	}
	// Prune expired nonces periodically
	if len(c.nonces) > 256 {
		cutoff := nowUnix - nonceTTLSeconds
		for k, seenAt := range c.nonces {
			if seenAt < cutoff {
				delete(c.nonces, k)
			}
		}
	}
	c.nonces[nonce] = nowUnix
	return nil
}

func (c *CryptoChannel) Encrypt(plaintext, aad []byte) ([]byte, error) {
	iv := make([]byte, gcmNonceSize)
	if _, err := rand.Read(iv); err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}
	return c.aead.Seal(iv, iv, plaintext, aad), nil
}

func (c *CryptoChannel) Decrypt(envelope, aad []byte) ([]byte, error) {
	if len(envelope) < gcmNonceSize+c.aead.Overhead() {
		return nil, ErrDecrypt
	}
	iv := envelope[:gcmNonceSize]
	ciphertext := envelope[gcmNonceSize:]
	plain, err := c.aead.Open(nil, iv, ciphertext, aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	return plain, nil
}
