//go:build linux && cgo && nelvi_xkb && nelvi_gtk_test

package nwc

/*
#cgo pkg-config: gtk+-3.0
#include <gtk/gtk.h>
static GtkWidget *nelvi_gtk_probe_open(void) {
 if (!gtk_init_check(NULL, NULL)) return NULL;
 GtkWidget *w = gtk_window_new(GTK_WINDOW_TOPLEVEL);
 gtk_window_set_title(GTK_WINDOW(w), "Nelvi GTK compatibility probe");
 gtk_window_set_default_size(GTK_WINDOW(w), 320, 200);
 gtk_container_add(GTK_CONTAINER(w), gtk_label_new("Nelvi NWC"));
 gtk_widget_show_all(w);
 return w;
}
*/
import "C"

import (
	"os"
	"runtime"
	"time"
)

// Test-only toolkit ABI. Never linked into the compositor or manager.
func runGTKProbe() bool {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	w := C.nelvi_gtk_probe_open()
	if w == nil {
		return false
	}
	defer C.gtk_widget_destroy(w)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		// Nonblocking main-loop dispatch; the parent verifies an actual mapped frame.
		C.g_main_context_iteration(nil, 0)
		if _, e := os.Stat(os.Getenv("NELVI_GTK_PROBE_DONE")); e == nil {
			return true
		}
		time.Sleep(2 * time.Millisecond)
	}
	return false
}
