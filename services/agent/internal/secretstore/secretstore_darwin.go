//go:build darwin

package secretstore

/*
#cgo LDFLAGS: -framework CoreFoundation -framework Security
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>
#include <stdlib.h>

static OSStatus relayprint_keychain_copy(
    const char *serviceUTF8,
    const char *accountUTF8,
    unsigned char **bytes,
    CFIndex *length) {
  CFStringRef service = CFStringCreateWithCString(kCFAllocatorDefault, serviceUTF8, kCFStringEncodingUTF8);
  CFStringRef account = CFStringCreateWithCString(kCFAllocatorDefault, accountUTF8, kCFStringEncodingUTF8);
  if (service == NULL || account == NULL) {
    if (service != NULL) CFRelease(service);
    if (account != NULL) CFRelease(account);
    return errSecAllocate;
  }
  const void *keys[] = {kSecClass, kSecAttrService, kSecAttrAccount, kSecReturnData, kSecMatchLimit};
  const void *values[] = {kSecClassGenericPassword, service, account, kCFBooleanTrue, kSecMatchLimitOne};
  CFDictionaryRef query = CFDictionaryCreate(
      kCFAllocatorDefault, keys, values, 5,
      &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
  if (query == NULL) {
    CFRelease(service);
    CFRelease(account);
    return errSecAllocate;
  }
  CFTypeRef result = NULL;
  OSStatus status = SecItemCopyMatching(query, &result);
  if (status == errSecSuccess) {
    if (result == NULL || CFGetTypeID(result) != CFDataGetTypeID()) {
      status = errSecDecode;
    } else {
      CFDataRef data = (CFDataRef)result;
      CFIndex size = CFDataGetLength(data);
      unsigned char *copy = malloc(size > 0 ? (size_t)size : 1);
      if (copy == NULL) {
        status = errSecAllocate;
      } else {
        if (size > 0) CFDataGetBytes(data, CFRangeMake(0, size), copy);
        *bytes = copy;
        *length = size;
      }
    }
  }
  if (result != NULL) CFRelease(result);
  if (query != NULL) CFRelease(query);
  CFRelease(service);
  CFRelease(account);
  return status;
}

static OSStatus relayprint_keychain_add(
    const char *serviceUTF8,
    const char *accountUTF8,
    const unsigned char *bytes,
    CFIndex length) {
  CFStringRef service = CFStringCreateWithCString(kCFAllocatorDefault, serviceUTF8, kCFStringEncodingUTF8);
  CFStringRef account = CFStringCreateWithCString(kCFAllocatorDefault, accountUTF8, kCFStringEncodingUTF8);
  CFDataRef data = CFDataCreate(kCFAllocatorDefault, bytes, length);
  if (service == NULL || account == NULL || data == NULL) {
    if (service != NULL) CFRelease(service);
    if (account != NULL) CFRelease(account);
    if (data != NULL) CFRelease(data);
    return errSecAllocate;
  }
  const void *keys[] = {kSecClass, kSecAttrService, kSecAttrAccount, kSecValueData};
  const void *values[] = {kSecClassGenericPassword, service, account, data};
  CFDictionaryRef attributes = CFDictionaryCreate(
      kCFAllocatorDefault, keys, values, 4,
      &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
  if (attributes == NULL) {
    CFRelease(data);
    CFRelease(service);
    CFRelease(account);
    return errSecAllocate;
  }
  OSStatus status = SecItemAdd(attributes, NULL);
  if (attributes != NULL) CFRelease(attributes);
  CFRelease(data);
  CFRelease(service);
  CFRelease(account);
  return status;
}
*/
import "C"

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"runtime"
	"unsafe"
)

const keychainService = "com.relayprint.desktop.secrets"

func platformMasterKey(dataDir string) ([]byte, error) {
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve secret namespace: %w", err)
	}
	digest := sha256.Sum256([]byte(abs))
	account := hex.EncodeToString(digest[:16])
	if key, found, err := readKeychainKey(account); err != nil || found {
		return key, err
	}
	key, err := newKey()
	if err != nil {
		return nil, err
	}
	serviceCString := C.CString(keychainService)
	accountCString := C.CString(account)
	defer C.free(unsafe.Pointer(serviceCString))
	defer C.free(unsafe.Pointer(accountCString))
	status := C.relayprint_keychain_add(
		serviceCString,
		accountCString,
		(*C.uchar)(unsafe.Pointer(&key[0])),
		C.CFIndex(len(key)),
	)
	runtime.KeepAlive(key)
	if status == C.errSecDuplicateItem {
		stored, found, readErr := readKeychainKey(account)
		if readErr != nil {
			return nil, readErr
		}
		if found {
			return stored, nil
		}
	}
	if status != C.errSecSuccess {
		return nil, fmt.Errorf("store RelayPrint key in macOS Keychain: OSStatus %d", int32(status))
	}
	return key, nil
}

func readKeychainKey(account string) ([]byte, bool, error) {
	serviceCString := C.CString(keychainService)
	accountCString := C.CString(account)
	defer C.free(unsafe.Pointer(serviceCString))
	defer C.free(unsafe.Pointer(accountCString))
	var data *C.uchar
	var length C.CFIndex
	status := C.relayprint_keychain_copy(serviceCString, accountCString, &data, &length)
	if status == C.errSecItemNotFound {
		return nil, false, nil
	}
	if status != C.errSecSuccess {
		return nil, false, fmt.Errorf("read RelayPrint key from macOS Keychain: OSStatus %d", int32(status))
	}
	if data == nil || length < 1 || length > 1024 {
		if data != nil {
			C.free(unsafe.Pointer(data))
		}
		return nil, false, fmt.Errorf("read RelayPrint key from macOS Keychain: invalid item length")
	}
	defer C.free(unsafe.Pointer(data))
	key, err := decodeStoredKey(C.GoBytes(unsafe.Pointer(data), C.int(length)))
	if err != nil {
		return nil, false, err
	}
	return key, true, nil
}
