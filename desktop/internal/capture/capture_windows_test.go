package capture

import "testing"

func TestSelectableWindows(t *testing.T) {
	const appWindow, toolWindow = 0x40000, 0x80
	for _, includeApp := range []bool{false, true} {
		if selectableWindow("Webview", appWindow, true, includeApp) != includeApp {
			t.Fatal("main window did not follow the capture choice")
		}
		for _, style := range []uintptr{0, toolWindow, toolWindow | appWindow} {
			if selectableWindow("Helper", style, true, includeApp) {
				t.Fatal("included a helper window")
			}
		}
		for _, class := range []string{"Progman", "WorkerW", "Shell_TrayWnd", "Shell_SecondaryTrayWnd"} {
			if selectableWindow(class, appWindow, false, includeApp) {
				t.Fatal("included the desktop or taskbar", class)
			}
		}
		if !selectableWindow("Other", 0, false, includeApp) {
			t.Fatal("excluded a different application")
		}
	}
}
