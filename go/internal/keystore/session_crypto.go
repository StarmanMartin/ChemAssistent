package keystore

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"math/big"
)

// The Secret Service's encrypted session "dh-ietf1024-sha256-aes128-cbc-pkcs7",
// as libsecret negotiates it: Diffie-Hellman in the 1024-bit Oakley group 2
// (RFC 2409), the shared secret (128 bytes, big endian) through HKDF-SHA256
// (no salt, no info) to an AES-128 key, secrets as AES-CBC with PKCS#7 padding
// and a random IV that travels in the secret's "parameters".

const dhAlgorithm = "dh-ietf1024-sha256-aes128-cbc-pkcs7"

const dhPrimeHex = "FFFFFFFFFFFFFFFFC90FDAA22168C234C4C6628B80DC1CD1" +
	"29024E088A67CC74020BBEA63B139B22514A08798E3404DD" +
	"EF9519B3CD3A431B302B0A6DF25F14374FE1356D6D51C245" +
	"E485B576625E7EC6F44C42E9A637ED6B0BFF5CB6F406B7ED" +
	"EE386BFB5A899FA5AE9F24117C4B1FE649286651ECE65381" +
	"FFFFFFFFFFFFFFFF"

const dhSize = 128 // bytes of the prime

var (
	dhPrime = func() *big.Int { p, _ := new(big.Int).SetString(dhPrimeHex, 16); return p }()
	dhBase  = big.NewInt(2)
)

type dhKeyPair struct {
	private *big.Int
	Public  []byte // dhSize bytes
}

func newDHKeyPair() (*dhKeyPair, error) {
	raw := make([]byte, dhSize)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	priv := new(big.Int).SetBytes(raw)
	priv.Mod(priv, new(big.Int).Sub(dhPrime, big.NewInt(3)))
	priv.Add(priv, big.NewInt(2)) // 2 .. p-2
	pub := new(big.Int).Exp(dhBase, priv, dhPrime)
	return &dhKeyPair{private: priv, Public: pub.FillBytes(make([]byte, dhSize))}, nil
}

// sessionKey is the AES key for the server's public key.
func (k *dhKeyPair) sessionKey(serverPublic []byte) ([]byte, error) {
	other := new(big.Int).SetBytes(serverPublic)
	if len(serverPublic) == 0 || other.Cmp(big.NewInt(1)) <= 0 || other.Cmp(new(big.Int).Sub(dhPrime, big.NewInt(1))) >= 0 {
		return nil, errors.New("the Secret Service sent an invalid public key")
	}
	shared := new(big.Int).Exp(other, k.private, dhPrime).FillBytes(make([]byte, dhSize))
	return hkdf.Key(sha256.New, shared, nil, "", 16)
}

func pkcs7Pad(data []byte) []byte {
	n := aes.BlockSize - len(data)%aes.BlockSize
	return append(append([]byte{}, data...), bytes.Repeat([]byte{byte(n)}, n)...)
}

func pkcs7Unpad(data []byte) ([]byte, error) {
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, errors.New("bad secret length")
	}
	n := int(data[len(data)-1])
	if n == 0 || n > aes.BlockSize || n > len(data) || !bytes.Equal(data[len(data)-n:], bytes.Repeat([]byte{byte(n)}, n)) {
		return nil, errors.New("bad secret padding")
	}
	return data[:len(data)-n], nil
}

// encryptSecret returns the IV (parameters) and the ciphertext (value).
func encryptSecret(key, plain []byte) (iv, value []byte, err error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	iv = make([]byte, aes.BlockSize)
	if _, err = rand.Read(iv); err != nil {
		return nil, nil, err
	}
	padded := pkcs7Pad(plain)
	value = make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(value, padded)
	return iv, value, nil
}

func decryptSecret(key, iv, value []byte) ([]byte, error) {
	if len(iv) != aes.BlockSize {
		return nil, errors.New("bad secret IV")
	}
	if len(value) == 0 || len(value)%aes.BlockSize != 0 {
		return nil, errors.New("bad secret length")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(value))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, value)
	return pkcs7Unpad(out)
}
