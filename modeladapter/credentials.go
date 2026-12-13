package modeladapter

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/zalando/go-keyring"
)

const localPrefix = "JIG_LOCAL_KEY_"
const service = "Jig.local.model"

var temporary sync.Map

// A reference is valid only for the endpoint selected in the local form.
func endpointID(endpoint string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(endpoint))))
}

func ValidEndpoint(endpoint string) bool {
	u, err := url.Parse(endpoint)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && !u.ForceQuery && u.RawQuery == "" && u.Fragment == ""
}

func LocalCredential(endpoint, mode, secret string) (string, error) {
	if !ValidEndpoint(endpoint) {
		return "", errors.New("请先填写有效的 HTTP(S) 模型地址")
	}
	if (mode == "save" || mode == "temp") && strings.TrimSpace(secret) == "" {
		return "", errors.New("请输入 Key")
	}
	id := endpointID(endpoint)
	ref := localPrefix + id
	var err error
	switch mode {
	case "temp":
		ref += fmt.Sprintf("_%x", randBytes())
		temporary.Store(ref, secret)
	case "save":
		err = keyring.Set(service, id, secret)
	case "load":
		_, ok := LookupCredential(endpoint, ref)
		if !ok {
			return "", errors.New("未找到系统凭据，请重新输入或使用环境变量")
		}
	case "delete":
		err = keyring.Delete(service, id)
		ref = ""
	default:
		return "", errors.New("不支持的凭据操作")
	}
	if err != nil {
		return "", errors.New("系统凭据操作失败，请检查凭据库或改用临时输入、环境变量")
	}
	return ref, nil
}

func randBytes() [16]byte {
	var b [16]byte
	rand.Read(b[:])
	return b
}

func LookupCredential(endpoint, ref string) (string, bool) {
	if !strings.HasPrefix(ref, localPrefix) {
		return os.LookupEnv(ref)
	}
	id := endpointID(endpoint)
	if ref == localPrefix+id {
		key, err := keyring.Get(service, id)
		if err != nil || key == "" {
			return "", false
		}
		return key, true
	}
	if strings.HasPrefix(ref, localPrefix+id+"_") {
		if key, ok := temporary.Load(ref); ok {
			return key.(string), true
		}
	}
	return "", false
}

// ForgetTemporaryCredential discards an uncommitted form's temporary key.
func ForgetTemporaryCredential(endpoint, ref string) {
	if strings.HasPrefix(ref, localPrefix+endpointID(endpoint)+"_") {
		temporary.Delete(ref)
	}
}
