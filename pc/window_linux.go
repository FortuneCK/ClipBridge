//go:build linux

// The ClipBridge window on Linux: a GTK window with a WebKitGTK view of the
// local UI. GTK runs on the main thread for the life of the program; closing
// the window only hides it, like on Windows.
package main

/*
#cgo pkg-config: gtk+-3.0 webkit2gtk-4.1
#include <stdlib.h>
#include <gtk/gtk.h>
#include <webkit2/webkit2.h>

static GtkWidget *cb_win = NULL;
static char *cb_url = NULL, *cb_icon = NULL, *cb_data = NULL;

static gboolean cb_on_delete(GtkWidget *w, GdkEvent *e, gpointer d) {
	gtk_widget_hide(w);
	return TRUE;
}

static void cb_open_external(const char *uri) {
	g_app_info_launch_default_for_uri(uri, NULL, NULL);
}

// Links to other sites open in the normal browser, not inside ClipBridge.
static gboolean cb_on_policy(WebKitWebView *v, WebKitPolicyDecision *dec, WebKitPolicyDecisionType type, gpointer d) {
	if (type != WEBKIT_POLICY_DECISION_TYPE_NAVIGATION_ACTION && type != WEBKIT_POLICY_DECISION_TYPE_NEW_WINDOW_ACTION)
		return FALSE;
	WebKitNavigationAction *act = webkit_navigation_policy_decision_get_navigation_action(WEBKIT_NAVIGATION_POLICY_DECISION(dec));
	const char *uri = webkit_uri_request_get_uri(webkit_navigation_action_get_request(act));
	if (uri && (g_str_has_prefix(uri, cb_url) || (type == WEBKIT_POLICY_DECISION_TYPE_NAVIGATION_ACTION && g_str_has_prefix(uri, "about:"))))
		return FALSE;
	if (uri) cb_open_external(uri);
	webkit_policy_decision_ignore(dec);
	return TRUE;
}

static void cb_create(void) {
	cb_win = gtk_window_new(GTK_WINDOW_TOPLEVEL);
	gtk_window_set_title(GTK_WINDOW(cb_win), "ClipBridge");
	gtk_window_set_default_size(GTK_WINDOW(cb_win), 1100, 720);
	gtk_widget_set_size_request(cb_win, 480, 420);
	if (cb_icon) gtk_window_set_icon_from_file(GTK_WINDOW(cb_win), cb_icon, NULL);

	WebKitWebsiteDataManager *dm = webkit_website_data_manager_new(
		"base-data-directory", cb_data, "base-cache-directory", cb_data, NULL);
	WebKitWebContext *ctx = webkit_web_context_new_with_website_data_manager(dm);
	GtkWidget *view = webkit_web_view_new_with_context(ctx);
	g_signal_connect(view, "decide-policy", G_CALLBACK(cb_on_policy), NULL);
	gtk_container_add(GTK_CONTAINER(cb_win), view);
	g_signal_connect(cb_win, "delete-event", G_CALLBACK(cb_on_delete), NULL);
	webkit_web_view_load_uri(WEBKIT_WEB_VIEW(view), cb_url);
	gtk_window_maximize(GTK_WINDOW(cb_win));
	gtk_widget_show_all(cb_win);
}

static gboolean cb_show_idle(gpointer d) {
	if (!cb_win) cb_create();
	gtk_widget_show(cb_win);
	gtk_window_present(GTK_WINDOW(cb_win));
	return G_SOURCE_REMOVE;
}

static void cb_show(void) { g_idle_add(cb_show_idle, NULL); }

static gboolean cb_quit_idle(gpointer d) { gtk_main_quit(); return G_SOURCE_REMOVE; }
static void cb_quit(void) { g_idle_add(cb_quit_idle, NULL); }

// Returns -1 if there is no display to open a window on.
static int cb_init(const char *url, const char *icon, const char *data) {
	g_set_prgname("clipbridge"); // window class; matches clipbridge.desktop so docks pin it as ClipBridge
	g_set_application_name("ClipBridge");
	if (!gtk_init_check(NULL, NULL)) return -1;
	cb_url = g_strdup(url);
	cb_icon = icon[0] ? g_strdup(icon) : NULL;
	cb_data = g_strdup(data);
	if (cb_icon) gtk_window_set_default_icon_from_file(cb_icon, NULL);
	return 0;
}

static void cb_run(void) { gtk_main(); }

static void cb_message(const char *msg) {
	GtkWidget *d = gtk_message_dialog_new(NULL, GTK_DIALOG_MODAL, GTK_MESSAGE_ERROR, GTK_BUTTONS_CLOSE, "%s", msg);
	gtk_window_set_title(GTK_WINDOW(d), "ClipBridge");
	gtk_dialog_run(GTK_DIALOG(d));
	gtk_widget_destroy(d);
}
*/
import "C"

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"unsafe"
)

func init() {
	// GTK must stay on the thread it started on: the main thread.
	runtime.LockOSThread()
}

var (
	gtkMu      sync.Mutex
	gtkState   int // 0 = not started, 1 = running, -1 = no display
	gtkPending bool
)

func openBrowser(url string) { _ = exec.Command("xdg-open", url).Start() }

// openWindow shows the ClipBridge window, creating it the first time.
func openWindow(url string) {
	gtkMu.Lock()
	defer gtkMu.Unlock()
	switch gtkState {
	case 0:
		gtkPending = true
	case 1:
		C.cb_show()
	default:
		openBrowser(url)
	}
}

// writeIcon puts the icon on disk for GTK and for the .desktop launcher.
func writeIcon() string {
	p := filepath.Join(dataDir(), "icon.png")
	if b, err := os.ReadFile(p); err != nil || len(b) != len(iconPNG) {
		if os.WriteFile(p, iconPNG, 0o644) != nil {
			return ""
		}
	}
	return p
}

// runGTK runs the window system on the main thread. It returns only if there
// is no display.
func runGTK(url string) {
	curl, cicon, cdata := C.CString(url), C.CString(writeIcon()), C.CString(filepath.Join(dataDir(), "webview"))
	defer C.free(unsafe.Pointer(curl))
	defer C.free(unsafe.Pointer(cicon))
	defer C.free(unsafe.Pointer(cdata))
	gtkMu.Lock()
	if C.cb_init(curl, cicon, cdata) != 0 {
		gtkState = -1
		pending := gtkPending
		gtkMu.Unlock()
		if pending {
			openBrowser(url)
		}
		return
	}
	gtkState = 1
	if gtkPending {
		C.cb_show()
	}
	gtkMu.Unlock()
	C.cb_run()
}

func gtkQuit() {
	gtkMu.Lock()
	defer gtkMu.Unlock()
	if gtkState == 1 {
		C.cb_quit()
	}
}

// gtkMessage shows an error box if a display is available.
func gtkMessage(msg string) bool {
	cs := C.CString(msg)
	defer C.free(unsafe.Pointer(cs))
	empty := C.CString("")
	defer C.free(unsafe.Pointer(empty))
	gtkMu.Lock()
	ok := gtkState == 1
	if gtkState == 0 {
		ok = C.cb_init(empty, empty, empty) == 0
		if ok {
			gtkState = 1
		}
	}
	gtkMu.Unlock()
	if ok {
		C.cb_message(cs)
	}
	return ok
}
