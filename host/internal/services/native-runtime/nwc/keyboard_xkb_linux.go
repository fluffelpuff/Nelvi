//go:build linux && cgo && nelvi_xkb

package nwc

/*
#cgo pkg-config: xkbcommon
#include <stdlib.h>
#include <xkbcommon/xkbcommon.h>
*/
import "C"
import "unsafe"

// The native compositor build must explicitly opt in and link the installed
// verified upstream development package. Host/manager builds remain pure Go.
func init() { newKeyboardEngine = openXKB }

type xkbEngine struct {
	context *C.struct_xkb_context
	mapRef  *C.struct_xkb_keymap
	state   *C.struct_xkb_state
	text    []byte
}

func openXKB(layout string) (keyboardEngine, error) {
	if layout != "de" && layout != "us" {
		return nil, ErrInput
	}
	k := &xkbEngine{}
	k.context = C.xkb_context_new(C.XKB_CONTEXT_NO_DEFAULT_INCLUDES | C.XKB_CONTEXT_NO_ENVIRONMENT_NAMES)
	if k.context == nil {
		return nil, ErrInput
	}
	fail := func() (keyboardEngine, error) { k.close(); return nil, ErrInput }
	path := C.CString("/usr/share/X11/xkb")
	defer C.free(unsafe.Pointer(path))
	if C.xkb_context_include_path_append(k.context, path) != 1 {
		return fail()
	}
	rules, model, l, empty := C.CString("evdev"), C.CString("pc105"), C.CString(layout), C.CString("")
	defer C.free(unsafe.Pointer(rules))
	defer C.free(unsafe.Pointer(model))
	defer C.free(unsafe.Pointer(l))
	defer C.free(unsafe.Pointer(empty))
	names := C.struct_xkb_rule_names{rules: rules, model: model, layout: l, variant: empty, options: empty}
	k.mapRef = C.xkb_keymap_new_from_names(k.context, &names, C.XKB_KEYMAP_COMPILE_NO_FLAGS)
	if k.mapRef == nil {
		return fail()
	}
	k.state = C.xkb_state_new(k.mapRef)
	if k.state == nil {
		return fail()
	}
	text := C.xkb_keymap_get_as_string(k.mapRef, C.XKB_KEYMAP_FORMAT_TEXT_V1)
	if text == nil {
		return fail()
	}
	defer C.free(unsafe.Pointer(text))
	k.text = append([]byte(C.GoString(text)), 0)
	if len(k.text) > 1<<20 {
		return fail()
	}
	return k, nil
}
func (k *xkbEngine) keymap() []byte { return k.text }
func (k *xkbEngine) valid(key uint32) bool {
	if key > 767 {
		return false
	}
	code := C.xkb_keycode_t(key + 8)
	return C.xkb_keymap_key_get_name(k.mapRef, code) != nil
}
func (k *xkbEngine) update(key uint32, down bool) {
	d := C.enum_xkb_key_direction(C.XKB_KEY_UP)
	if down {
		d = C.XKB_KEY_DOWN
	}
	C.xkb_state_update_key(k.state, C.xkb_keycode_t(key+8), d)
}
func (k *xkbEngine) modifiers() [4]uint32 {
	return [4]uint32{uint32(C.xkb_state_serialize_mods(k.state, C.XKB_STATE_MODS_DEPRESSED)), uint32(C.xkb_state_serialize_mods(k.state, C.XKB_STATE_MODS_LATCHED)), uint32(C.xkb_state_serialize_mods(k.state, C.XKB_STATE_MODS_LOCKED)), uint32(C.xkb_state_serialize_layout(k.state, C.XKB_STATE_LAYOUT_EFFECTIVE))}
}
func (k *xkbEngine) close() {
	if k.state != nil {
		C.xkb_state_unref(k.state)
		k.state = nil
	}
	if k.mapRef != nil {
		C.xkb_keymap_unref(k.mapRef)
		k.mapRef = nil
	}
	if k.context != nil {
		C.xkb_context_unref(k.context)
		k.context = nil
	}
}
