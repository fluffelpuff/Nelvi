//go:build linux && cgo && nelvi_vp8

package ngs

/*
#cgo pkg-config: vpx
#include <stdlib.h>
#include <stdint.h>
#include <vpx/vpx_encoder.h>
#include <vpx/vp8cx.h>
typedef struct { vpx_codec_ctx_t ctx; vpx_image_t *img; int initialized; uint64_t pts; } nelvi_vp8;
static void nelvi_vp8_close(nelvi_vp8 *e){if(!e)return;if(e->initialized)vpx_codec_destroy(&e->ctx);if(e->img)vpx_img_free(e->img);free(e);}
static nelvi_vp8 *nelvi_vp8_open(unsigned w,unsigned h){
 nelvi_vp8 *e=calloc(1,sizeof(*e)); if(!e)return NULL;
 vpx_codec_enc_cfg_t c; if(vpx_codec_enc_config_default(vpx_codec_vp8_cx(),&c,0)!=VPX_CODEC_OK)goto fail;
 c.g_w=w;c.g_h=h;c.g_threads=2;c.g_timebase.num=1;c.g_timebase.den=30;c.g_lag_in_frames=0;c.rc_end_usage=VPX_CBR;c.rc_target_bitrate=1800;c.kf_max_dist=60;c.rc_dropframe_thresh=0;
 if(vpx_codec_enc_init(&e->ctx,vpx_codec_vp8_cx(),&c,0)!=VPX_CODEC_OK)goto fail;e->initialized=1;
 if(vpx_codec_control(&e->ctx,VP8E_SET_CPUUSED,8)!=VPX_CODEC_OK)goto fail;
 e->img=vpx_img_alloc(NULL,VPX_IMG_FMT_I420,w,h,16);if(!e->img)goto fail;return e;
 fail:nelvi_vp8_close(e);return NULL;
}
static const uint8_t *nelvi_rgb(const uint8_t *src,unsigned sw,unsigned sh,unsigned w,unsigned h,unsigned x,unsigned y){return src+4*((size_t)(y*sh/h)*sw+x*sw/w);}
static int nelvi_vp8_encode(nelvi_vp8 *e,const uint8_t *src,unsigned sw,unsigned sh,const void **out,size_t *n,int *key){
 unsigned w=e->img->d_w,h=e->img->d_h;vpx_image_t *im=e->img;
 for(unsigned y=0;y<h;y++)for(unsigned x=0;x<w;x++){const uint8_t *p=nelvi_rgb(src,sw,sh,w,h,x,y);im->planes[0][y*im->stride[0]+x]=((66*p[0]+129*p[1]+25*p[2]+128)>>8)+16;}
 for(unsigned y=0;y<h;y+=2)for(unsigned x=0;x<w;x+=2){int r=0,g=0,b=0;for(unsigned dy=0;dy<2;dy++)for(unsigned dx=0;dx<2;dx++){const uint8_t *p=nelvi_rgb(src,sw,sh,w,h,x+dx,y+dy);r+=p[0];g+=p[1];b+=p[2];}r/=4;g/=4;b/=4;im->planes[1][y/2*im->stride[1]+x/2]=((-38*r-74*g+112*b+128)>>8)+128;im->planes[2][y/2*im->stride[2]+x/2]=((112*r-94*g-18*b+128)>>8)+128;}
 vpx_enc_frame_flags_t flags=e->pts==0?VPX_EFLAG_FORCE_KF:0;
 if(vpx_codec_encode(&e->ctx,im,e->pts++,1,flags,VPX_DL_REALTIME)!=VPX_CODEC_OK)return -1;
 vpx_codec_iter_t it=NULL;const vpx_codec_cx_pkt_t *p;while((p=vpx_codec_get_cx_data(&e->ctx,&it))){if(p->kind==VPX_CODEC_CX_FRAME_PKT){*out=p->data.frame.buf;*n=p->data.frame.sz;*key=!!(p->data.frame.flags&VPX_FRAME_IS_KEY);return 0;}}return -1;
}
*/
import "C"
import "unsafe"

const motionAvailable = true

type vp8Encoder struct{ e *C.nelvi_vp8 }

func newMotionEncoder(w, h uint32) (motionEncoder, error) {
	e := C.nelvi_vp8_open(C.uint(w), C.uint(h))
	if e == nil {
		return nil, errMotion
	}
	return &vp8Encoder{e}, nil
}
func (e *vp8Encoder) Close() {
	if e.e != nil {
		C.nelvi_vp8_close(e.e)
		e.e = nil
	}
}
func (e *vp8Encoder) Encode(p []byte, w, h uint32) ([]byte, bool, error) {
	if e.e == nil || w == 0 || h == 0 || uint64(len(p)) != uint64(w)*uint64(h)*4 {
		return nil, false, errMotion
	}
	var out unsafe.Pointer
	var n C.size_t
	var key C.int
	if C.nelvi_vp8_encode(e.e, (*C.uint8_t)(unsafe.Pointer(&p[0])), C.uint(w), C.uint(h), &out, &n, &key) != 0 || n == 0 || n > maxMotionPacket {
		return nil, false, errMotion
	}
	return C.GoBytes(out, C.int(n)), key != 0, nil
}
