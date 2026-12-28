//go:build windows

package hlog

import "testing"

func TestServiceLogDir(t *testing.T) {
	tests := []struct {
		name, programData, systemDrive, want string
	}{
		{"from ProgramData", `D:\Data`, "C:", `D:\Data\MyHome\logs`},
		{"from SystemDrive", "", "E:", `E:\ProgramData\MyHome\logs`},
		{"nothing set", "", "", `C:\ProgramData\MyHome\logs`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ProgramData", tt.programData)
			t.Setenv("SystemDrive", tt.systemDrive)
			if got := serviceLogDir(); got != tt.want {
				t.Errorf("serviceLogDir() = %q, want %q", got, tt.want)
			}
		})
	}
}
