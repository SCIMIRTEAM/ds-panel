//go:build ignore

// release-sign.go 生成 Ed25519 发布密钥、签名 checksums.txt 并派生/校验公钥。
// 私钥仅通过环境变量或 0600 文件读取，不通过命令行参数传递。
//
// 生成密钥（仅输出一次，请妥善离线保存）：
//
//	go run scripts/release-sign.go -genkey
//
// 从私钥派生 Base64 公钥：
//
//	DS_PANEL_RELEASE_SIGNING_KEY=<base64> go run scripts/release-sign.go -pubkey
//
// 签名 checksums.txt：
//
//	DS_PANEL_RELEASE_SIGNING_KEY=<base64> go run scripts/release-sign.go -sign -in checksums.txt -out checksums.txt.sig
//
// 验证签名：
//
//	DS_PANEL_RELEASE_PUBLIC_KEY=<base64> go run scripts/release-sign.go -verify -in checksums.txt -sig checksums.txt.sig
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"ds-panel/internal/buildinfo"
	"ds-panel/internal/upgrade"
)

func readSecret(envKey, filePath string) (string, error) {
	if filePath != "" {
		b, err := os.ReadFile(filePath)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(b)), nil
	}
	v := strings.TrimSpace(os.Getenv(envKey))
	if v == "" {
		return "", fmt.Errorf("环境变量 %s 未设置（私钥不得通过命令行参数传入）", envKey)
	}
	return v, nil
}

func run() error {
	genKey := flag.Bool("genkey", false, "generate a new Ed25519 release keypair")
	builtinPubKey := flag.Bool("builtin-pubkey", false, "print the official release public key embedded in the source")
	pubKey := flag.Bool("pubkey", false, "print base64 public key derived from private key")
	sign := flag.Bool("sign", false, "sign checksums file with Ed25519 private key")
	verify := flag.Bool("verify", false, "verify checksums.txt signature")
	inPath := flag.String("in", "", "input file (checksums.txt)")
	outPath := flag.String("out", "", "output signature file (base64)")
	sigPath := flag.String("sig", "", "signature file to verify (checksums.txt.sig)")
	keyEnv := flag.String("key-env", "DS_PANEL_RELEASE_SIGNING_KEY", "env var holding base64 private key or seed")
	keyFile := flag.String("key-file", "", "file holding base64 private key or seed")
	pubEnv := flag.String("pub-env", "DS_PANEL_RELEASE_PUBLIC_KEY", "env var holding base64 public key")
	pubFile := flag.String("pub-file", "", "file holding base64 public key")
	flag.Parse()

	modes := 0
	for _, b := range []bool{*genKey, *builtinPubKey, *pubKey, *sign, *verify} {
		if b {
			modes++
		}
	}
	if modes != 1 {
		return errors.New("必须且只能指定 -genkey、-builtin-pubkey、-pubkey、-sign、-verify 之一")
	}

	if *builtinPubKey {
		fmt.Println(buildinfo.ReleasePublicKey)
		return nil
	}

	if *genKey {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		seed := priv.Seed()
		fmt.Printf("私钥（Base64 编码的 32 字节种子，配置为 GitHub Secret %s）:\n%s\n\n", *keyEnv, base64.StdEncoding.EncodeToString(seed))
		fmt.Printf("公钥（Base64 编码的 32 字节公钥，自建更新源可配置为额外可信公钥）:\n%s\n", base64.StdEncoding.EncodeToString(pub))
		return nil
	}

	if *pubKey {
		raw, err := readSecret(*keyEnv, *keyFile)
		if err != nil {
			return err
		}
		priv, err := upgrade.ParsePrivateKey(raw)
		if err != nil {
			return err
		}
		pub, ok := priv.Public().(ed25519.PublicKey)
		if !ok {
			return errors.New("无法派生 Ed25519 公钥")
		}
		fmt.Println(base64.StdEncoding.EncodeToString(pub))
		return nil
	}

	if *sign {
		if *inPath == "" || *outPath == "" {
			return errors.New("-sign 需要 -in 与 -out")
		}
		raw, err := readSecret(*keyEnv, *keyFile)
		if err != nil {
			return err
		}
		priv, err := upgrade.ParsePrivateKey(raw)
		if err != nil {
			return err
		}
		data, err := readLimited(*inPath, 16<<20)
		if err != nil {
			return err
		}
		sig := ed25519.Sign(priv, data)
		if err := os.WriteFile(*outPath, []byte(base64.StdEncoding.EncodeToString(sig)+"\n"), 0644); err != nil {
			return err
		}
		return nil
	}

	// verify
	if *inPath == "" || *sigPath == "" {
		return errors.New("-verify 需要 -in 与 -sig")
	}
	var pubRaw string
	var err error
	if *pubFile != "" {
		pubRaw, err = readSecret("", *pubFile)
	} else {
		pubRaw, err = readSecret(*pubEnv, "")
	}
	if err != nil {
		return err
	}
	pub, err := upgrade.ParsePublicKey(pubRaw)
	if err != nil {
		return err
	}
	data, err := readLimited(*inPath, 16<<20)
	if err != nil {
		return err
	}
	sigRaw, err := readLimited(*sigPath, 1<<20)
	if err != nil {
		return err
	}
	if err := upgrade.VerifyChecksumsSignature(data, string(sigRaw), []ed25519.PublicKey{pub}); err != nil {
		return errors.New("Ed25519 签名校验失败")
	}
	fmt.Println("签名校验通过")
	return nil
}

func readLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("文件超过大小限制: %s", path)
	}
	return b, nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "release-sign:", err)
		os.Exit(1)
	}
}
