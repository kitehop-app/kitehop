package main

import (
	"bytes"
	"context"
	"os/exec"
	"time"
)

func machineID() ([]byte, error) {
	ctx, stop := context.WithTimeout(context.Background(), 4*time.Second)
	defer stop()
	out, err := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
	if err != nil {
		return nil, err
	}
	for _, line := range bytes.Split(out, []byte{'\n'}) {
		if _, value, ok := bytes.Cut(line, []byte("\"IOPlatformUUID\" = ")); ok {
			return bytes.Trim(bytes.TrimSpace(value), "\""), nil
		}
	}
	return nil, errInstallation
}
