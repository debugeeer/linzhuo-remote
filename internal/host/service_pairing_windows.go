//go:build windows

package host

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"lanremote/internal/pairing"
)

const serviceKeyPath = `SYSTEM\CurrentControlSet\Services\LinzhuoService`
const pairingKey = "PrivatePairing"
const ownerValue = "PairingOwnerSID"

// SetServicePairingOwner records the identity that authorized the elevated
// installation. This lives in the SCM-protected service key, outside ProgramData.
func SetServicePairingOwner() error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, serviceKeyPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(ownerValue, user.User.Sid.String())
}

// An existing open registry handle retains its granted access after a DACL
// change. Create the per-owner session key with its final DACL in one syscall.
var regCreatePairingKey = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegCreateKeyExW")

func pairingSessionKey(parent registry.Key, ownerSID, instance string) (registry.Key, string, error) {
	aclText := "D:P(A;;KA;;;SY)(A;;KA;;;BA)"
	if ownerSID != "" {
		sid, err := windows.StringToSid(ownerSID)
		if err != nil {
			return 0, "", err
		}
		ownerSID = sid.String()
		aclText += "(A;;KR;;;" + ownerSID + ")"
	}
	sd, err := windows.SecurityDescriptorFromString(aclText)
	if err != nil {
		return 0, "", err
	}
	name := pairingKey + "-" + instance
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, "", err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	var key registry.Key
	var disposition uint32
	const regOptionVolatile = 1
	status, _, _ := regCreatePairingKey.Call(uintptr(parent), uintptr(unsafe.Pointer(namePtr)), 0, 0, regOptionVolatile,
		registry.SET_VALUE|windows.READ_CONTROL, uintptr(unsafe.Pointer(&sa)), uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&disposition)))
	if status != 0 {
		return 0, "", syscall.Errno(status)
	}
	// An unexpected existing key must never receive a credential.
	if disposition != 1 {
		key.Close()
		return 0, "", windows.ERROR_ALREADY_EXISTS
	}
	return key, name, nil
}

func pairingOwnerSID(svc registry.Key) (string, error) {
	owner, _, err := svc.GetStringValue(ownerValue)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	return owner, err
}

// An unreadable key is not evidence of an unclaimed legacy installation.
func serviceOwnerMissing() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, serviceKeyPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	owner, err := pairingOwnerSID(k)
	return err == nil && owner == ""
}

func publishServiceInvite(invite string) (string, func(), error) {
	svc, err := registry.OpenKey(registry.LOCAL_MACHINE, serviceKeyPath, registry.QUERY_VALUE|registry.CREATE_SUB_KEY)
	if err != nil {
		return "", nil, err
	}
	defer svc.Close()
	ownerSID, err := pairingOwnerSID(svc)
	if err != nil {
		return "", nil, err
	}
	// Legacy installations restrict the invite to SYSTEM and elevated administrators.
	var nonce [16]byte
	rand.Read(nonce[:])
	instance := hex.EncodeToString(nonce[:])
	key, name, err := pairingSessionKey(svc, ownerSID, instance)
	if err != nil {
		return "", nil, err
	}
	defer key.Close()
	remove := func() { _ = registry.DeleteKey(registry.LOCAL_MACHINE, serviceKeyPath+`\`+name) }
	if err := key.SetStringValue("Invite", invite); err != nil {
		remove()
		return "", nil, err
	}
	return instance, remove, nil
}

func readServiceInvite(instance, address string) string {
	if len(instance) != 32 {
		return ""
	}
	if _, err := hex.DecodeString(instance); err != nil {
		return ""
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, serviceKeyPath+`\`+pairingKey+"-"+instance, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	raw, _, err := k.GetStringValue("Invite")
	if err != nil {
		return ""
	}
	invite, err := pairing.Parse(raw)
	if err != nil || invite.Address.String() != address {
		return ""
	}
	return raw
}
