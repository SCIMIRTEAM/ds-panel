package backup

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"golang.org/x/crypto/pbkdf2"
)

const (
	formatMagic    = "DSBKP01\x00"
	chunkSize      = 1 << 20
	maxHeaderBytes = 64 << 10
	pbkdf2Rounds   = 210000
	maxChunkSealed = chunkSize + 64
)

var ErrCrypto = errors.New("backup encryption or decryption failed")

type keyMaterial struct {
	passphraseFile   string
	keyFile          string
	allowUnencrypted bool
}

func (k keyMaterial) validate() error {
	if k.passphraseFile != "" && k.keyFile != "" {
		return errors.New("specify either passphrase-file or key-file, not both")
	}
	if k.passphraseFile == "" && k.keyFile == "" && !k.allowUnencrypted {
		return errors.New("encryption required: provide --passphrase-file or --key-file, or explicitly pass --allow-unencrypted")
	}
	return nil
}

func loadEncryptionKey(km keyMaterial, salt []byte) ([]byte, error) {
	if km.passphraseFile != "" {
		b, err := readSecretFile(km.passphraseFile, 4096)
		if err != nil {
			return nil, errors.New("cannot read passphrase file")
		}
		pass := strings.TrimRight(string(b), "\r\n")
		if pass == "" || strings.ContainsRune(pass, 0) {
			return nil, errors.New("passphrase must be non-empty")
		}
		return pbkdf2.Key([]byte(pass), salt, pbkdf2Rounds, 32, sha256.New), nil
	}
	b, err := readSecretFile(km.keyFile, 256)
	if err != nil {
		return nil, errors.New("cannot read backup encryption key file")
	}
	key, err := parseKeyBytes(b)
	if err != nil {
		return nil, errors.New("backup key file must contain a 32-byte raw, hex or base64 key")
	}
	return key, nil
}

func parseKeyBytes(b []byte) ([]byte, error) {
	if len(b) == 32 {
		return b, nil
	}
	s := strings.TrimSpace(string(b))
	if raw, err := hex.DecodeString(s); err == nil && len(raw) == 32 {
		return raw, nil
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.RawURLEncoding} {
		if raw, err := enc.DecodeString(s); err == nil && len(raw) == 32 {
			return raw, nil
		}
	}
	return nil, ErrCrypto
}

func readSecretFile(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, ErrCrypto
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

type encHeader struct {
	KDF  string `json:"kdf"`
	Salt string `json:"salt,omitempty"`
	Iter int    `json:"iter,omitempty"`
}

func writeEncrypted(dst io.Writer, src io.Reader, km keyMaterial) error {
	header := encHeader{KDF: "raw-key"}
	var salt []byte
	if km.passphraseFile != "" {
		salt = make([]byte, 16)
		if _, err := rand.Read(salt); err != nil {
			return err
		}
		header.KDF = "pbkdf2-sha256"
		header.Salt = hex.EncodeToString(salt)
		header.Iter = pbkdf2Rounds
	}
	key, err := loadEncryptionKey(km, salt)
	if err != nil {
		return err
	}
	return writeEncryptedWithKey(dst, src, key, header)
}

func writeEncryptedWithKey(dst io.Writer, src io.Reader, key []byte, header encHeader) error {
	hb, err := json.Marshal(header)
	if err != nil || len(hb) > maxHeaderBytes {
		return ErrCrypto
	}
	aead, err := newBackupAEAD(key)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(dst, formatMagic); err != nil {
		return err
	}
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(hb)))
	if _, err := dst.Write(lenBuf[:]); err != nil {
		return err
	}
	if _, err := dst.Write(hb); err != nil {
		return err
	}
	headerSum := sha256.Sum256(hb)
	var index uint64
	buf := make([]byte, chunkSize)
	for {
		n, readErr := io.ReadFull(src, buf)
		last := readErr == io.EOF || readErr == io.ErrUnexpectedEOF
		if readErr != nil && !last {
			return readErr
		}
		if n == 0 && !last {
			continue
		}
		aad := chunkAAD(headerSum[:], index, last)
		sealed := aead.Seal(nil, nil, buf[:n], aad)
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(sealed)))
		if _, err := dst.Write(lenBuf[:]); err != nil {
			return err
		}
		if _, err := dst.Write(sealed); err != nil {
			return err
		}
		clear(buf[:n])
		index++
		if last {
			return nil
		}
	}
}

func readEncrypted(dst io.Writer, src io.Reader, km keyMaterial) error {
	magic := make([]byte, len(formatMagic))
	if _, err := io.ReadFull(src, magic); err != nil || string(magic) != formatMagic {
		return ErrCrypto
	}
	var lenBuf [4]byte
	if _, err := io.ReadFull(src, lenBuf[:]); err != nil {
		return ErrCrypto
	}
	hlen := binary.BigEndian.Uint32(lenBuf[:])
	if hlen == 0 || hlen > maxHeaderBytes {
		return ErrCrypto
	}
	hb := make([]byte, hlen)
	if _, err := io.ReadFull(src, hb); err != nil {
		return ErrCrypto
	}
	var header encHeader
	if json.Unmarshal(hb, &header) != nil {
		return ErrCrypto
	}
	var salt []byte
	switch header.KDF {
	case "pbkdf2-sha256":
		salt, _ = hex.DecodeString(header.Salt)
		if len(salt) != 16 || header.Iter < 1 || header.Iter > 5000000 {
			return ErrCrypto
		}
	case "raw-key":
		if header.Salt != "" {
			return ErrCrypto
		}
	default:
		return ErrCrypto
	}
	if header.KDF == "pbkdf2-sha256" {
		key, err := derivePassphraseKey(km.passphraseFile, salt, header.Iter)
		if err != nil {
			return err
		}
		return openStream(dst, src, key, hb)
	}
	if km.keyFile == "" {
		return ErrCrypto
	}
	key, err := loadEncryptionKey(keyMaterial{keyFile: km.keyFile}, nil)
	if err != nil {
		return ErrCrypto
	}
	return openStream(dst, src, key, hb)
}

func derivePassphraseKey(passFile string, salt []byte, iter int) ([]byte, error) {
	if passFile == "" {
		return nil, ErrCrypto
	}
	b, err := readSecretFile(passFile, 4096)
	if err != nil {
		return nil, ErrCrypto
	}
	pass := strings.TrimRight(string(b), "\r\n")
	if pass == "" || strings.ContainsRune(pass, 0) {
		return nil, ErrCrypto
	}
	return pbkdf2.Key([]byte(pass), salt, iter, 32, sha256.New), nil
}

func openStream(dst io.Writer, src io.Reader, key, hb []byte) error {
	aead, err := newBackupAEAD(key)
	if err != nil {
		return ErrCrypto
	}
	br := bufio.NewReader(src)
	headerSum := sha256.Sum256(hb)
	var index uint64
	var lenBuf [4]byte
	for {
		if _, err := io.ReadFull(br, lenBuf[:]); err != nil {
			return ErrCrypto
		}
		size := binary.BigEndian.Uint32(lenBuf[:])
		if size < 28 || size > maxChunkSealed {
			return ErrCrypto
		}
		sealed := make([]byte, size)
		if _, err := io.ReadFull(br, sealed); err != nil {
			return ErrCrypto
		}
		// Peek one byte without consuming to know whether this is the final chunk.
		_, peekErr := br.Peek(1)
		last := peekErr == io.EOF
		if peekErr != nil && peekErr != io.EOF {
			return ErrCrypto
		}
		plain, err := aead.Open(nil, nil, sealed, chunkAAD(headerSum[:], index, last))
		if err != nil {
			return ErrCrypto
		}
		if len(plain) > chunkSize || (!last && len(plain) != chunkSize) {
			return ErrCrypto
		}
		if _, err := dst.Write(plain); err != nil {
			return err
		}
		index++
		if last {
			return nil
		}
	}
}

func newBackupAEAD(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, ErrCrypto
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrCrypto
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func chunkAAD(headerSum []byte, index uint64, last bool) []byte {
	var b bytes.Buffer
	b.WriteString("ds-panel-backup/chunk/v1/")
	b.Write(headerSum)
	var idx [8]byte
	binary.BigEndian.PutUint64(idx[:], index)
	b.Write(idx[:])
	if last {
		b.WriteByte(1)
	} else {
		b.WriteByte(0)
	}
	return b.Bytes()
}

func isEncryptedPrefix(head []byte) bool {
	return len(head) == len(formatMagic) && string(head) == formatMagic
}
