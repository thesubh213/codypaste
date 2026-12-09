//go:build windows

package machineid

import (
	"golang.org/x/sys/windows/registry"
)

// platformID reads the Windows MachineGuid, the OS-level installation
// identifier (HKLM\SOFTWARE\Microsoft\Cryptography\MachineGuid).
func platformID() (string, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Cryptography`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return "", err
	}
	defer k.Close()
	raw, _, err := k.GetStringValue("MachineGuid")
	if err != nil {
		return "", err
	}
	return raw, nil
}
