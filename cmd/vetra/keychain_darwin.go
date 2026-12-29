package main

import (
	"runtime"
	"strings"
	"sync"

	"github.com/ebitengine/purego"

	"vetra/internal/telegram"
)

// SecItem works with a local, file-based user keychain on macOS without
// a provisioned application group. There is no shell, process argument,
// sync flag or temporary credentials file.
const (
	sshService   = "org.vetra.community.telegram.ssh"
	secDuplicate = -25299
	secMissing   = -25300
)

type securityAPI struct {
	library     uintptr
	key         map[string]id
	userDefault func(*id) int32
	get         func(id, *id) int32
	add         func(id, *id) int32
	update      func(id, id) int32
	remove      func(id) int32
	release     func(id)
}

func bindSymbol(lib uintptr, name string, out any) bool {
	p, e := purego.Dlsym(lib, name)
	if e != nil || p == 0 {
		return false
	}
	purego.RegisterFunc(out, p)
	return true
}

// Framework handles and the exported CFString constants live for the process.
// Get the native type of each data symbol directly instead of copying private
// string values from a particular release of macOS.
var loadSecurity = sync.OnceValue(func() *securityAPI {
	lib, e := purego.Dlopen("/System/Library/Frameworks/Security.framework/Security", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if e != nil {
		return nil
	}
	api := &securityAPI{library: lib, key: make(map[string]id)}
	var constant func(uintptr, string) *id
	if !bindSymbol(purego.RTLD_DEFAULT, "dlsym", &constant) {
		return nil
	}
	for name, fn := range map[string]any{
		"SecKeychainCopyDefault": &api.userDefault,
		"SecItemCopyMatching":    &api.get, "SecItemAdd": &api.add,
		"SecItemUpdate": &api.update, "SecItemDelete": &api.remove, "CFRelease": &api.release,
	} {
		if !bindSymbol(lib, name, fn) {
			return nil
		}
	}
	for _, name := range []string{"Class", "ClassGenericPassword", "AttrService", "AttrAccount", "AttrLabel", "MatchSearchList", "UseKeychain", "UseAuthenticationUI", "UseAuthenticationUIFail", "MatchLimit", "MatchLimitOne", "ReturnData", "ValueData"} {
		p := constant(lib, "kSec"+name)
		if p == nil || *p == 0 {
			return nil
		}
		api.key[name] = *p
	}
	return api
})

// Production always uses the current user's default keychain. Only the native
// integration test supplies a private keychain instead.
type darwinKeychain struct {
	isolated id
}

type keychainQuery struct {
	*securityAPI
	target           id
	service, account id
}

func (v darwinKeychain) run(account string, work func(keychainQuery) error) error {
	if account == "" {
		return telegram.ErrKeychain
	}
	api := loadSecurity()
	if api == nil {
		return telegram.ErrKeychain
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := send(class("NSAutoreleasePool"), "new")
	defer send(pool, "drain")
	target := v.isolated
	if target == 0 {
		if api.userDefault(&target) != 0 || target == 0 {
			return telegram.ErrKeychain
		}
		defer api.release(target)
	}
	return work(keychainQuery{api, target, text(sshService), text(account)})
}
func (q keychainQuery) fields(items ...id) id {
	m := send(class("NSMutableDictionary"), "dictionary")
	for i := 0; i < len(items); i += 2 {
		send(m, "setObject:forKey:", items[i+1], items[i])
	}
	return m
}
func (q keychainQuery) item(adding bool) id {
	k := q.key
	m := q.fields(k["Class"], k["ClassGenericPassword"], k["AttrService"], q.service, k["AttrAccount"], q.account)
	if adding {
		send(m, "setObject:forKey:", q.target, k["UseKeychain"])
	} else {
		list := send(class("NSArray"), "arrayWithObject:", q.target)
		send(m, "setObject:forKey:", list, k["MatchSearchList"])
	}
	return m
}

func (v darwinKeychain) Get(account string, silent bool) (string, error) {
	var result string
	err := v.run(account, func(q keychainQuery) error {
		m, k := q.item(false), q.key
		send(m, "setObject:forKey:", send(class("NSNumber"), "numberWithBool:", true), k["ReturnData"])
		send(m, "setObject:forKey:", k["MatchLimitOne"], k["MatchLimit"])
		if silent {
			send(m, "setObject:forKey:", k["UseAuthenticationUIFail"], k["UseAuthenticationUI"])
		}
		var data id
		switch q.get(m, &data) {
		case secMissing:
			return telegram.ErrMissingPassword
		case 0:
		default:
			return telegram.ErrKeychain
		}
		if data == 0 {
			return telegram.ErrKeychain
		}
		defer q.release(data)
		if !nativeBool(data, "isKindOfClass:", class("NSData")) {
			return telegram.ErrKeychain
		}
		n := int(send(data, "length"))
		if n < 1 || n > 4096 {
			return telegram.ErrKeychain
		}
		buf := make([]byte, n)
		defer clear(buf)
		send(data, "getBytes:length:", &buf[0], n)
		result = string(buf)
		if strings.ContainsRune(result, 0) {
			result = ""
			return telegram.ErrKeychain
		}
		return nil
	})
	return result, err
}

func (v darwinKeychain) Put(account, secret string) error {
	if len(secret) == 0 || len(secret) > 4096 || strings.ContainsRune(secret, 0) {
		return telegram.ErrKeychainSave
	}
	return v.run(account, func(q keychainQuery) error {
		buf := []byte(secret)
		defer clear(buf)
		data := send(class("NSData"), "dataWithBytes:length:", &buf[0], len(buf))
		m, k := q.item(true), q.key
		send(m, "setObject:forKey:", text("Vetra · Telegram SSH"), k["AttrLabel"])
		send(m, "setObject:forKey:", data, k["ValueData"])
		status := q.add(m, nil)
		if status == secDuplicate {
			status = q.update(q.item(false), q.fields(k["ValueData"], data))
		}
		if status != 0 {
			return telegram.ErrKeychainSave
		}
		return nil
	})
}

func (v darwinKeychain) Delete(account string) error {
	return v.run(account, func(q keychainQuery) error {
		status := q.remove(q.item(false))
		if status != 0 && status != secMissing {
			return telegram.ErrKeychainSave
		}
		return nil
	})
}
