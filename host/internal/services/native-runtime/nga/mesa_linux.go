//go:build linux && cgo && nelvi_nga

package nga

/*
#cgo LDFLAGS: -ldl
#include <dlfcn.h>
#include <stdint.h>
#include <stdlib.h>
// Narrow ABI glue only. Library names and all control/rendering logic are
// owned by Go. Types match EGL 1.5, GBM and GLES 3.0 public ABI.
// Use a parenthesized type list for the cast, and a separate declaration list.
#define R(ret,name,decl,types,params) static ret call_##name decl { return ((ret (*) types)dlsym(lib,#name)) params; }
#define V(name,decl,types,params) static void call_##name decl { ((void (*) types)dlsym(lib,#name)) params; }
R(void*,gbm_create_device,(void*lib,int fd),(int),(fd))
V(gbm_device_destroy,(void*lib,void*d),(void*),(d))
R(void*,eglGetPlatformDisplay,(void*lib,unsigned p,void*d,const intptr_t*a),(unsigned,void*,const intptr_t*),(p,d,a))
R(unsigned,eglInitialize,(void*lib,void*d,int*a,int*b),(void*,int*,int*),(d,a,b))
R(unsigned,eglBindAPI,(void*lib,unsigned a),(unsigned),(a))
R(unsigned,eglChooseConfig,(void*lib,void*d,const int*a,void**c,int n,int*k),(void*,const int*,void**,int,int*),(d,a,c,n,k))
R(void*,eglCreateContext,(void*lib,void*d,void*c,void*s,const int*a),(void*,void*,void*,const int*),(d,c,s,a))
R(unsigned,eglMakeCurrent,(void*lib,void*d,void*a,void*b,void*c),(void*,void*,void*,void*),(d,a,b,c))
R(unsigned,eglDestroyContext,(void*lib,void*d,void*c),(void*,void*),(d,c))
R(unsigned,eglTerminate,(void*lib,void*d),(void*),(d))
R(const char*,eglQueryString,(void*lib,void*d,int n),(void*,int),(d,n))
R(unsigned,eglReleaseThread,(void*lib),(void),())
static const char* call_driver(void*lib,void*d) {
 void (*(*get)(const char*))(void)=dlsym(lib,"eglGetProcAddress");
 const char*(*fn)(void*)=(const char*(*)(void*))get("eglGetDisplayDriverName");
 return fn?fn(d):NULL;
}
R(const unsigned char*,glGetString,(void*lib,unsigned n),(unsigned),(n))
R(unsigned,glGetError,(void*lib),(void),())
V(glGetIntegerv,(void*lib,unsigned n,int*p),(unsigned,int*),(n,p))
R(unsigned,glCreateShader,(void*lib,unsigned n),(unsigned),(n))
static void call_shaderSource(void*lib,unsigned s,const char*text) { ((void(*)(unsigned,int,const char*const*,const int*))dlsym(lib,"glShaderSource"))(s,1,&text,NULL); }
V(glCompileShader,(void*lib,unsigned s),(unsigned),(s))
V(glGetShaderiv,(void*lib,unsigned s,unsigned n,int*p),(unsigned,unsigned,int*),(s,n,p))
V(glDeleteShader,(void*lib,unsigned s),(unsigned),(s))
R(unsigned,glCreateProgram,(void*lib),(void),())
V(glAttachShader,(void*lib,unsigned p,unsigned s),(unsigned,unsigned),(p,s))
V(glLinkProgram,(void*lib,unsigned p),(unsigned),(p))
V(glGetProgramiv,(void*lib,unsigned p,unsigned n,int*v),(unsigned,unsigned,int*),(p,n,v))
V(glDeleteProgram,(void*lib,unsigned p),(unsigned),(p))
V(glUseProgram,(void*lib,unsigned p),(unsigned),(p))
R(int,glGetUniformLocation,(void*lib,unsigned p,const char*n),(unsigned,const char*),(p,n))
V(glUniform1i,(void*lib,int l,int a),(int,int),(l,a))
V(glUniform2i,(void*lib,int l,int a,int b),(int,int,int),(l,a,b))
V(glUniform4i,(void*lib,int l,int a,int b,int c,int d),(int,int,int,int,int),(l,a,b,c,d))
V(glGenTextures,(void*lib,int n,unsigned*p),(int,unsigned*),(n,p))
V(glDeleteTextures,(void*lib,int n,const unsigned*p),(int,const unsigned*),(n,p))
V(glActiveTexture,(void*lib,unsigned n),(unsigned),(n))
V(glBindTexture,(void*lib,unsigned t,unsigned n),(unsigned,unsigned),(t,n))
V(glTexParameteri,(void*lib,unsigned t,unsigned p,int n),(unsigned,unsigned,int),(t,p,n))
V(glTexImage2D,(void*lib,unsigned t,int l,int i,int w,int h,int b,unsigned f,unsigned y,const void*p),(unsigned,int,int,int,int,int,unsigned,unsigned,const void*),(t,l,i,w,h,b,f,y,p))
V(glGenFramebuffers,(void*lib,int n,unsigned*p),(int,unsigned*),(n,p))
V(glDeleteFramebuffers,(void*lib,int n,const unsigned*p),(int,const unsigned*),(n,p))
V(glBindFramebuffer,(void*lib,unsigned t,unsigned n),(unsigned,unsigned),(t,n))
V(glFramebufferTexture2D,(void*lib,unsigned t,unsigned a,unsigned tt,unsigned n,int l),(unsigned,unsigned,unsigned,unsigned,int),(t,a,tt,n,l))
R(unsigned,glCheckFramebufferStatus,(void*lib,unsigned t),(unsigned),(t))
V(glClearBufferuiv,(void*lib,unsigned t,int n,const unsigned*p),(unsigned,int,const unsigned*),(t,n,p))
V(glViewport,(void*lib,int x,int y,int w,int h),(int,int,int,int),(x,y,w,h))
V(glDisable,(void*lib,unsigned n),(unsigned),(n))
V(glPixelStorei,(void*lib,unsigned n,int p),(unsigned,int),(n,p))
V(glDrawArrays,(void*lib,unsigned m,int f,int n),(unsigned,int,int),(m,f,n))
V(glReadPixels,(void*lib,int x,int y,int w,int h,unsigned f,unsigned t,void*p),(int,int,int,int,unsigned,unsigned,void*),(x,y,w,h,f,t,p))
*/
import "C"

import (
	"context"
	"errors"
	"nelvi.host/internal/services/native-runtime/common"
	"strings"
	"unsafe"
)

const (
	texture2D       = 0x0de1
	texture0        = 0x84c0
	framebuffer     = 0x8d40
	colorAttachment = 0x8ce0
	rgba8ui         = 0x8d7c
	rgbaInteger     = 0x8d99
	unsignedByte    = 0x1401
	r32i            = 0x8235
	redInteger      = 0x8d94
	intType         = 0x1404
)

// Fixed release-owned libraries from the immutable Alpine application root.
// This backend is not permission to load packages or grant a device. No dlopen
// occurs on the default software path, including systems without Mesa.
var mesaSymbols = [][]string{
	{"gbm_create_device", "gbm_device_destroy"},
	{"eglGetPlatformDisplay", "eglInitialize", "eglBindAPI", "eglChooseConfig", "eglCreateContext", "eglMakeCurrent", "eglDestroyContext", "eglTerminate", "eglQueryString", "eglReleaseThread", "eglGetProcAddress"},
	strings.Fields("glGetString glGetError glGetIntegerv glCreateShader glShaderSource glCompileShader glGetShaderiv glDeleteShader glCreateProgram glAttachShader glLinkProgram glGetProgramiv glDeleteProgram glUseProgram glGetUniformLocation glUniform1i glUniform2i glUniform4i glGenTextures glDeleteTextures glActiveTexture glBindTexture glTexParameteri glTexImage2D glGenFramebuffers glDeleteFramebuffers glBindFramebuffer glFramebufferTexture2D glCheckFramebufferStatus glClearBufferuiv glViewport glDisable glPixelStorei glDrawArrays glReadPixels"),
}

func init() { openGraphicsDevice = openMesa }

type mesaDevice struct {
	libs                 [3]unsafe.Pointer
	gbm, display, ctx    unsafe.Pointer
	initialized, current bool
	program              C.uint
	locations            map[string]C.int
	obs                  BackendObservation
}

func loadMesa(path string, symbols []string) (unsafe.Pointer, error) {
	p := C.CString(path)
	defer C.free(unsafe.Pointer(p))
	lib := C.dlopen(p, C.RTLD_NOW|C.RTLD_LOCAL)
	if lib == nil {
		return nil, ErrHardwareUnavailable
	}
	for _, name := range symbols {
		n := C.CString(name)
		v := C.dlsym(lib, n)
		C.free(unsafe.Pointer(n))
		if v == nil {
			C.dlclose(lib)
			return nil, ErrHardwareUnavailable
		}
	}
	return lib, nil
}
func openMesa(fd int, id RenderNodeIdentity) (graphicsDevice, error) {
	if common.VerifyRenderFD(fd, id) != nil {
		return nil, ErrDevice
	}
	m := &mesaDevice{}
	fail := func() (graphicsDevice, error) { return nil, errors.Join(ErrHardwareUnavailable, m.close()) }
	for i, path := range []string{"/usr/lib/libgbm.so.1", "/usr/lib/libEGL.so.1", "/usr/lib/libGLESv2.so.2"} {
		l, e := loadMesa(path, mesaSymbols[i])
		if e != nil {
			return fail()
		}
		m.libs[i] = l
	}
	gbm, egl, gl := m.libs[0], m.libs[1], m.libs[2]
	m.gbm = C.call_gbm_create_device(gbm, C.int(fd))
	if m.gbm == nil {
		return fail()
	}
	m.display = C.call_eglGetPlatformDisplay(egl, 0x31d7, m.gbm, nil)
	if m.display == nil {
		return fail()
	}
	var major, minor C.int
	if C.call_eglInitialize(egl, m.display, &major, &minor) == 0 {
		return fail()
	}
	m.initialized = true
	if major < 1 || major == 1 && minor < 5 {
		return fail()
	}
	ext := strings.Fields(C.GoString(C.call_eglQueryString(egl, m.display, 0x3055)))
	has := func(s string) bool {
		for _, v := range ext {
			if v == s {
				return true
			}
		}
		return false
	}
	if !has("EGL_KHR_surfaceless_context") || !has("EGL_MESA_query_driver") || C.call_eglBindAPI(egl, 0x30a0) == 0 {
		return fail()
	}
	attrs := []C.int{0x3040, 0x40, 0x3033, 0, 0x3038}
	var config unsafe.Pointer
	var count C.int
	if C.call_eglChooseConfig(egl, m.display, &attrs[0], &config, 1, &count) == 0 || count != 1 {
		return fail()
	}
	ca := []C.int{0x3098, 3, 0x3038}
	m.ctx = C.call_eglCreateContext(egl, m.display, config, nil, &ca[0])
	if m.ctx == nil {
		return fail()
	}
	if C.call_eglMakeCurrent(egl, m.display, nil, nil, m.ctx) == 0 {
		return fail()
	}
	m.current = true
	renderer := C.GoString((*C.char)(unsafe.Pointer(C.call_glGetString(gl, 0x1f01))))
	vendor := C.GoString((*C.char)(unsafe.Pointer(C.call_glGetString(gl, 0x1f00))))
	driver := C.GoString(C.call_driver(egl, m.display))
	if !hardwareDriver(driver, renderer, vendor) {
		return fail()
	}
	var maxTex C.int
	C.call_glGetIntegerv(gl, 0x0d33, &maxTex)
	if maxTex < common.MaxWidth {
		return fail()
	}
	if m.makeProgram() != nil {
		return fail()
	}
	m.obs = BackendObservation{Name: "hardware", Driver: driver, Renderer: renderer, DeviceMajor: 226, DeviceMinor: uint32(id.Rdev & 0xff)}
	return m, nil
}
func (m *mesaDevice) observation() BackendObservation { return m.obs }
func (m *mesaDevice) close() error {
	var e error
	egl, gl := m.libs[1], m.libs[2]
	if m.current {
		if m.program != 0 {
			C.call_glDeleteProgram(gl, m.program)
			m.program = 0
		}
		if C.call_eglMakeCurrent(egl, m.display, nil, nil, nil) == 0 {
			e = ErrHardwareLost
		}
		m.current = false
	}
	if m.ctx != nil {
		if C.call_eglDestroyContext(egl, m.display, m.ctx) == 0 {
			e = ErrHardwareLost
		}
		m.ctx = nil
	}
	if m.initialized {
		if C.call_eglTerminate(egl, m.display) == 0 {
			e = ErrHardwareLost
		}
		m.initialized = false
	}
	if egl != nil {
		if C.call_eglReleaseThread(egl) == 0 {
			e = ErrHardwareLost
		}
	}
	if m.gbm != nil {
		C.call_gbm_device_destroy(m.libs[0], m.gbm)
		m.gbm = nil
	}
	for i := len(m.libs) - 1; i >= 0; i-- {
		if m.libs[i] != nil {
			if C.dlclose(m.libs[i]) != 0 {
				e = ErrHardwareLost
			}
			m.libs[i] = nil
		}
	}
	return e
}

const vertexShader = `#version 300 es
void main(){ vec2 p=vec2(float((gl_VertexID<<1)&2),float(gl_VertexID&2));gl_Position=vec4(p*2.0-1.0,0.0,1.0); }
`

// Integer texelFetch and integer source-over avoid floating point and fixed
// function blending discrepancies, including repeated translucent layers.
// Texture row zero is the canonical top row; glReadPixels starts at row zero
// as well, so logical y is deliberately independent of display orientation.
const fragmentShader = `#version 300 es
precision highp float; precision highp int;
uniform highp usampler2D previousFrame, sourceImage;
uniform highp isampler2D sampleMap;
uniform ivec4 clipRect;
uniform ivec2 sourceSize;
uniform int transform, opacity;
layout(location=0) out highp uvec4 pixel;
void main(){
 ivec2 p=ivec2(gl_FragCoord.xy);
 uvec4 dst=texelFetch(previousFrame,p,0);
 if(p.x<clipRect.x||p.y<clipRect.y||p.x>=clipRect.z||p.y>=clipRect.w){pixel=dst;return;}
 int x=texelFetch(sampleMap,ivec2(p.x,0),0).r;
 int y=texelFetch(sampleMap,ivec2(p.y,1),0).r;
 ivec2 s=ivec2(x,y);
 int t=transform%4;
 if(t==1)s=ivec2(sourceSize.x-1-y,x);
 if(t==2)s=sourceSize-ivec2(1)-s;
 if(t==3)s=ivec2(y,sourceSize.y-1-x);
 if(transform>=4)s.x=sourceSize.x-1-s.x;
 uvec4 src=(texelFetch(sourceImage,s,0)*uint(opacity)+127u)/255u;
 pixel=src+(dst*(255u-src.a)+127u)/255u;
}
`

func (m *mesaDevice) makeProgram() error {
	gl := m.libs[2]
	compile := func(kind C.uint, text string) (C.uint, error) {
		s := C.call_glCreateShader(gl, kind)
		if s == 0 {
			return 0, ErrHardwareUnavailable
		}
		p := C.CString(text)
		C.call_shaderSource(gl, s, p)
		C.free(unsafe.Pointer(p))
		C.call_glCompileShader(gl, s)
		var ok C.int
		C.call_glGetShaderiv(gl, s, 0x8b81, &ok)
		if ok != 1 {
			C.call_glDeleteShader(gl, s)
			return 0, ErrHardwareUnavailable
		}
		return s, nil
	}
	v, e := compile(0x8b31, vertexShader)
	if e != nil {
		return e
	}
	defer C.call_glDeleteShader(gl, v)
	f, e := compile(0x8b30, fragmentShader)
	if e != nil {
		return e
	}
	defer C.call_glDeleteShader(gl, f)
	m.program = C.call_glCreateProgram(gl)
	if m.program == 0 {
		return ErrHardwareUnavailable
	}
	C.call_glAttachShader(gl, m.program, v)
	C.call_glAttachShader(gl, m.program, f)
	C.call_glLinkProgram(gl, m.program)
	var ok C.int
	C.call_glGetProgramiv(gl, m.program, 0x8b82, &ok)
	if ok != 1 {
		return ErrHardwareUnavailable
	}
	m.locations = map[string]C.int{}
	for _, name := range []string{"previousFrame", "sourceImage", "sampleMap", "clipRect", "sourceSize", "transform", "opacity"} {
		p := C.CString(name)
		i := C.call_glGetUniformLocation(gl, m.program, p)
		C.free(unsafe.Pointer(p))
		if i < 0 {
			return ErrHardwareUnavailable
		}
		m.locations[name] = i
	}
	return m.glError()
}
func (m *mesaDevice) glError() error {
	if C.call_glGetError(m.libs[2]) != 0 {
		return ErrHardwareLost
	}
	return nil
}
func (m *mesaDevice) bind(unit int, tex C.uint) {
	gl := m.libs[2]
	C.call_glActiveTexture(gl, C.uint(texture0+unit))
	C.call_glBindTexture(gl, texture2D, tex)
}
func (m *mesaDevice) allocate(unit int, tex C.uint, w, h int, internal C.int, format, kind C.uint, ptr unsafe.Pointer) error {
	gl := m.libs[2]
	m.bind(unit, tex)
	for _, p := range []C.uint{0x2800, 0x2801} {
		C.call_glTexParameteri(gl, texture2D, p, 0x2600)
	}
	for _, p := range []C.uint{0x2802, 0x2803} {
		C.call_glTexParameteri(gl, texture2D, p, 0x812f)
	}
	C.call_glTexImage2D(gl, texture2D, 0, internal, C.int(w), C.int(h), 0, format, kind, ptr)
	return m.glError()
}
func (m *mesaDevice) target(tex C.uint) error {
	gl := m.libs[2]
	C.call_glFramebufferTexture2D(gl, framebuffer, colorAttachment, texture2D, tex, 0)
	if C.call_glCheckFramebufferStatus(gl, framebuffer) != 0x8cd5 {
		return ErrHardwareLost
	}
	return m.glError()
}

func (m *mesaDevice) compose(ctx context.Context, b *common.Budget, w, h uint32, layers []prepared, out []byte) error {
	gl := m.libs[2]
	size := uint64(w) * uint64(h) * 4
	mapWidth := int(max(w, h))
	mapBytes := uint64(mapWidth) * 8
	// Two ping-pong targets, at most one source texture, and an exact axis
	// lookup texture. All are per job, not per window. No cache survives.
	var maxSource uint64
	for _, l := range layers {
		maxSource = max(maxSource, uint64(l.width*l.height*4))
	}
	if size*2+maxSource+mapBytes > common.GraphicsBudget {
		return ErrHardwareCapacity
	}
	var textures [4]C.uint
	var fbo C.uint
	C.call_glGenTextures(gl, 4, &textures[0])
	defer C.call_glDeleteTextures(gl, 4, &textures[0])
	C.call_glGenFramebuffers(gl, 1, &fbo)
	defer C.call_glDeleteFramebuffers(gl, 1, &fbo)
	if fbo == 0 || textures[0] == 0 || textures[1] == 0 || textures[2] == 0 || textures[3] == 0 {
		return ErrHardwareLost
	}
	C.call_glBindFramebuffer(gl, framebuffer, fbo)
	C.call_glViewport(gl, 0, 0, C.int(w), C.int(h))
	C.call_glPixelStorei(gl, 0x0cf5, 1)
	C.call_glPixelStorei(gl, 0x0d05, 1)
	for _, n := range []C.uint{0x0be2, 0x0c11, 0x0b71, 0x0b90, 0x0b44, 0x0bd0} {
		C.call_glDisable(gl, n)
	}
	for _, t := range textures[:2] {
		if e := m.allocate(0, t, int(w), int(h), rgba8ui, rgbaInteger, unsignedByte, nil); e != nil {
			return e
		}
	}
	if e := m.target(textures[0]); e != nil {
		return e
	}
	var zero [4]C.uint
	C.call_glClearBufferuiv(gl, 0x1800, 0, &zero[0])
	if e := m.glError(); e != nil {
		return e
	}
	C.call_glUseProgram(gl, m.program)
	loc := m.locations
	C.call_glUniform1i(gl, loc["previousFrame"], 0)
	C.call_glUniform1i(gl, loc["sourceImage"], 1)
	C.call_glUniform1i(gl, loc["sampleMap"], 2)
	front := 0
	for _, l := range layers {
		if e := ctx.Err(); e != nil {
			return e
		}
		if l.clip.empty() || l.opacity == 0 {
			continue
		}
		if l.clip.x0 < 0 || l.clip.y0 < 0 || l.clip.x1 > int64(w) || l.clip.y1 > int64(h) {
			return ErrScene
		}
		// The same exact int64 sampling rule as the software renderer. A narrow
		// axis map avoids overflowing GLSL 32-bit arithmetic with large offsets.
		e := b.WithScratch(mapBytes, func(raw []byte) error {
			coords := unsafe.Slice((*int32)(unsafe.Pointer(&raw[0])), mapWidth*2)
			fillAxisMap(coords[:mapWidth], l.clip.x0, l.clip.x1, l.dest.x0, l.dest.x1, l.source.x0, l.source.x1, l.fixed)
			fillAxisMap(coords[mapWidth:], l.clip.y0, l.clip.y1, l.dest.y0, l.dest.y1, l.source.y0, l.source.y1, l.fixed)
			return m.allocate(2, textures[3], mapWidth, 2, r32i, redInteger, intType, unsafe.Pointer(&raw[0]))
		})
		if e != nil {
			if errors.Is(e, common.ErrBudget) {
				return ErrHardwareCapacity
			}
			return e
		}
		e = b.WithScratch(uint64(l.width*l.height*4), func(raw []byte) error {
			if _, e := l.lease.ReadAt(raw, 0); e != nil {
				return e
			}
			return m.allocate(1, textures[2], int(l.width), int(l.height), rgba8ui, rgbaInteger, unsignedByte, unsafe.Pointer(&raw[0]))
		})
		if e != nil {
			if errors.Is(e, common.ErrBudget) {
				return ErrHardwareCapacity
			}
			return e
		}
		back := 1 - front
		if e := m.target(textures[back]); e != nil {
			return e
		}
		m.bind(0, textures[front])
		m.bind(1, textures[2])
		m.bind(2, textures[3])
		C.call_glUniform4i(gl, loc["clipRect"], C.int(l.clip.x0), C.int(l.clip.y0), C.int(l.clip.x1), C.int(l.clip.y1))
		C.call_glUniform2i(gl, loc["sourceSize"], C.int(l.width), C.int(l.height))
		C.call_glUniform1i(gl, loc["transform"], C.int(l.transform))
		C.call_glUniform1i(gl, loc["opacity"], C.int(l.opacity))
		C.call_glDrawArrays(gl, 4, 0, 3)
		if e := m.glError(); e != nil {
			return e
		}
		front = back
	}
	if e := m.target(textures[front]); e != nil {
		return e
	}
	// ES guarantees integer RGBA/UNSIGNED_INT readback. A driver may also
	// advertise direct RGBA/UNSIGNED_BYTE; use it only when reported.
	var format, kind C.int
	C.call_glGetIntegerv(gl, 0x8b9b, &format)
	C.call_glGetIntegerv(gl, 0x8b9a, &kind)
	if e := m.glError(); e != nil {
		return e
	}
	if format == rgbaInteger && kind == unsignedByte {
		C.call_glReadPixels(gl, 0, 0, C.int(w), C.int(h), rgbaInteger, unsignedByte, unsafe.Pointer(&out[0]))
		return m.glError()
	}
	rows := min(uint32(16), h)
	err := b.WithScratch(uint64(w)*uint64(rows)*16, func(raw []byte) error {
		for y := uint32(0); y < h; y += rows {
			if e := ctx.Err(); e != nil {
				return e
			}
			n := min(rows, h-y)
			C.call_glReadPixels(gl, 0, C.int(y), C.int(w), C.int(n), rgbaInteger, 0x1405, unsafe.Pointer(&raw[0]))
			if e := m.glError(); e != nil {
				return e
			}
			values := unsafe.Slice((*uint32)(unsafe.Pointer(&raw[0])), int(w*n*4))
			for i, v := range values {
				if v > 255 {
					return ErrHardwareLost
				}
				out[int(y*w*4)+i] = byte(v)
			}
		}
		return nil
	})
	if errors.Is(err, common.ErrBudget) {
		return ErrHardwareCapacity
	}
	return err

}
