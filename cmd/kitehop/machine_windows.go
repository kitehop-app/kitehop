package main

import "golang.org/x/sys/windows/registry"

func machineID() ([]byte, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Cryptography`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return nil, err
	}
	defer k.Close()
	id, _, err := k.GetStringValue("MachineGuid")
	return []byte(id), err
}
