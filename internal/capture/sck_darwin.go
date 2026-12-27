//go:build darwin && cgo

package capture

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework CoreMedia -framework CoreVideo -framework CoreGraphics -framework IOSurface -framework CoreAudio -framework VideoToolbox -framework Foundation

#import <ScreenCaptureKit/ScreenCaptureKit.h>
#import <CoreMedia/CoreMedia.h>
#import <CoreVideo/CoreVideo.h>
#import <CoreGraphics/CoreGraphics.h>
#import <IOSurface/IOSurface.h>
#import <CoreAudio/CoreAudio.h>
#import <VideoToolbox/VideoToolbox.h>
#import <Foundation/Foundation.h>
#import <objc/message.h>
#include <dlfcn.h>
#include <errno.h>
#include <math.h>
#include <pthread.h>
#include <stdatomic.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

static int sckWriteAll(int fd, const uint8_t *buf, size_t len) {
    size_t sent = 0;
    while (sent < len) {
        ssize_t n = write(fd, buf + sent, len - sent);
        if (n > 0) {
            sent += (size_t)n;
            continue;
        }
        if (n < 0 && errno == EINTR) {
            continue;
        }
        // EPIPE is expected when Go closes the reader during teardown.
        return -1;
    }
    return 0;
}

static inline void putBE16(uint8_t *dst, uint16_t v) {
    dst[0] = (uint8_t)(v >> 8);
    dst[1] = (uint8_t)(v & 0xff);
}

static inline void putBE32(uint8_t *dst, uint32_t v) {
    dst[0] = (uint8_t)(v >> 24);
    dst[1] = (uint8_t)((v >> 16) & 0xff);
    dst[2] = (uint8_t)((v >> 8) & 0xff);
    dst[3] = (uint8_t)(v & 0xff);
}

// Load ScreenCaptureKit dynamically so the Universal binary stays compatible
// with macOS 12.0-12.2 (including older Intel Macs) without a load-time dylib
// dependency on ScreenCaptureKit.framework (introduced in macOS 12.3).
static void *g_sckHandle = NULL;
static int g_sckLoaded = 0;

static int ensureSCKLoaded(void) {
    static dispatch_once_t onceToken;
    dispatch_once(&onceToken, ^{
        g_sckHandle = dlopen("/System/Library/Frameworks/ScreenCaptureKit.framework/ScreenCaptureKit", RTLD_LAZY | RTLD_LOCAL);
        if (g_sckHandle != NULL &&
            NSClassFromString(@"SCStream") != nil &&
            NSClassFromString(@"SCShareableContent") != nil &&
            NSClassFromString(@"SCContentFilter") != nil &&
            NSClassFromString(@"SCStreamConfiguration") != nil) {
            g_sckLoaded = 1;
        }
    });
    return g_sckLoaded;
}

static NSString *sckFrameInfoStatusKey(void) {
    static NSString *cachedKey = nil;
    static dispatch_once_t onceToken;
    dispatch_once(&onceToken, ^{
        if (ensureSCKLoaded() && g_sckHandle != NULL) {
            NSString * __unsafe_unretained *sym = (NSString * __unsafe_unretained *)dlsym(g_sckHandle, "SCStreamFrameInfoStatus");
            if (sym && *sym) {
                cachedKey = *sym;
            }
        }
        if (!cachedKey) {
            cachedKey = @"SCStreamFrameInfoStatus";
        }
    });
    return cachedKey;
}

static int linzhuoSCKVideoSupported(void) {
    if (@available(macOS 12.3, *)) {
        return ensureSCKLoaded();
    }
    return 0;
}

static int linzhuoSCKAudioSupported(void) {
    if (@available(macOS 13.0, *)) {
        return ensureSCKLoaded();
    }
    return 0;
}

// Dynamically load CGDisplayStream from CoreGraphics so macOS 12.x (where
// ScreenCaptureKit v1.0 frequently stalls with zero frames on Intel dual-GPU
// Macs) gets zero-copy GPU-scaled IOSurface -> VideoToolbox capture without
// triggering macOS 14/15 SDK deprecation errors.
typedef const void *LinzhuoCGDSRef;
typedef void (^LinzhuoCGDSHandler)(int32_t status, uint64_t displayTime, IOSurfaceRef frameSurface, const void *updateRef);
typedef LinzhuoCGDSRef (*LinzhuoCGDSCreateFn)(
    CGDirectDisplayID display, size_t outputWidth, size_t outputHeight,
    int32_t pixelFormat, CFDictionaryRef properties,
    dispatch_queue_t queue, LinzhuoCGDSHandler handler);
typedef CGError (*LinzhuoCGDSOpFn)(LinzhuoCGDSRef stream);

static struct {
    int loaded;
    LinzhuoCGDSCreateFn create;
    LinzhuoCGDSOpFn start;
    LinzhuoCGDSOpFn stop;
    CFStringRef keyShowCursor;
    CFStringRef keyMinFrameTime;
    CFStringRef keyQueueDepth;
    CFStringRef keyPreserveAspect;
    CFStringRef keyYCbCrMatrix;
    CFStringRef valYCbCr709;
} g_cgds;

static CFStringRef loadCFStringSym(void *handle, const char *name) {
    CFStringRef *sym = (CFStringRef *)dlsym(handle, name);
    return (sym && *sym) ? *sym : NULL;
}

static int ensureCGDSLoaded(void) {
    static dispatch_once_t onceToken;
    dispatch_once(&onceToken, ^{
        void *cg = dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", RTLD_LAZY | RTLD_LOCAL);
        if (!cg) {
            return;
        }
        g_cgds.create = (LinzhuoCGDSCreateFn)dlsym(cg, "CGDisplayStreamCreateWithDispatchQueue");
        g_cgds.start = (LinzhuoCGDSOpFn)dlsym(cg, "CGDisplayStreamStart");
        g_cgds.stop = (LinzhuoCGDSOpFn)dlsym(cg, "CGDisplayStreamStop");
        g_cgds.keyShowCursor = loadCFStringSym(cg, "kCGDisplayStreamShowCursor");
        g_cgds.keyMinFrameTime = loadCFStringSym(cg, "kCGDisplayStreamMinimumFrameTime");
        g_cgds.keyQueueDepth = loadCFStringSym(cg, "kCGDisplayStreamQueueDepth");
        g_cgds.keyPreserveAspect = loadCFStringSym(cg, "kCGDisplayStreamPreserveAspectRatio");
        g_cgds.keyYCbCrMatrix = loadCFStringSym(cg, "kCGDisplayStreamYCbCrMatrix");
        g_cgds.valYCbCr709 = loadCFStringSym(cg, "kCGDisplayStreamYCbCrMatrix_ITU_R_709_2");
        if (g_cgds.create && g_cgds.start && g_cgds.stop) {
            g_cgds.loaded = 1;
        }
    });
    return g_cgds.loaded;
}

static int linzhuoCGDSVideoSupported(void) {
    // macOS 15 Sequoia deprecates/blocks CGDisplayStream in favor of mature ScreenCaptureKit.
    if (@available(macOS 15.0, *)) {
        return 0;
    }
    return ensureCGDSLoaded();
}

static int linzhuoPreferCGDS(void) {
    // Prefer ScreenCaptureKit on macOS 13.0+; on macOS 12.x prefer zero-copy
    // CGDisplayStream which talks directly to WindowServer without Monterey's
    // replayd/SLContentStream zero-frame stall.
    if (@available(macOS 13.0, *)) {
        return 0;
    }
    return ensureCGDSLoaded();
}

static const int sckMinimumBitrateKbps = 500;

static OSStatus linzhuoVTSetAverageBitrate(VTCompressionSessionRef session, int kbps) {
    int64_t bitsPerSecond = (int64_t)kbps * 1000LL;
    return VTSessionSetProperty(session, kVTCompressionPropertyKey_AverageBitRate,
                                (__bridge CFNumberRef)@(bitsPerSecond));
}

static OSStatus linzhuoVTSetDataRateLimit(VTCompressionSessionRef session, int kbps) {
    // Allow a 1.5x burst allowance averaged over 2.0s so a 4K recovery IDR
    // right after a live downward bitrate step is not dropped by VideoToolbox.
    int64_t bytesPerWindow = (int64_t)kbps * 1000LL / 8LL * 3LL;
    return VTSessionSetProperty(session, kVTCompressionPropertyKey_DataRateLimits,
                                (__bridge CFArrayRef)@[ @(bytesPerWindow), @(2.0) ]);
}

static void linzhuoCalcScaledSize(size_t srcW, size_t srcH, int maxW, int maxH, size_t *outW, size_t *outH) {
    double scale = 1.0;
    if (maxW > 0 && (double)maxW / (double)srcW < scale) {
        scale = (double)maxW / (double)srcW;
    }
    if (maxH > 0 && (double)maxH / (double)srcH < scale) {
        scale = (double)maxH / (double)srcH;
    }
    size_t w = (size_t)llround((double)srcW * scale);
    size_t h = (size_t)llround((double)srcH * scale);
    size_t alignedW = (w + 8) & ~(size_t)15;
    if (maxW > 0 && alignedW > (size_t)maxW) {
        alignedW = ((size_t)maxW) & ~(size_t)15;
    }
    w = alignedW >= 16 ? alignedW : (w & ~(size_t)1);
    h = h & ~(size_t)1;
    if (maxH > 0 && h > (size_t)maxH) {
        h = ((size_t)maxH) & ~(size_t)1;
    }
    if (w < 16) w = 16;
    if (h < 16) h = 16;
    *outW = w;
    *outH = h;
}

@interface LinzhuoSCKSession : NSObject <SCStreamOutput, SCStreamDelegate> {
@public
    _Atomic int _stopped;
    _Atomic int _inFlight;
    _Atomic int _vtLastErr;
    _Atomic int _keyFramePending;
    _Atomic uint64_t _capFrames;
    CGDirectDisplayID _captureDisplay;
    _Atomic uint64_t _lastKeyMs;
    _Atomic uint64_t _lastKeySubmitMs;
    pthread_mutex_t _writeLock;
    int _pipeFD;
    VTCompressionSessionRef _vtSession;
    LinzhuoCGDSRef _cgdsStream;
    CVPixelBufferRef _lastPixelBuf;
    IOSurfaceRef _lastSurface;
    uint64_t _frameCount;
    uint64_t _lastFrameMs;
    uint64_t _keyIntervalActiveMs;
    uint64_t _keyIntervalIdleMs;
    int64_t _lastPTS90k;
    _Atomic int _targetFPS;
    int _captureFPS;
    int _lastFrameGateFPS;
    int64_t _nextFramePTS90k;
    int _bitrateKbps;
    int _llrcEnabled;
    int _maxInFlight;
    uint8_t *_copyBuf;
    size_t _copyCap;
}
@property (nonatomic, strong) id stream;
@property (nonatomic, strong) dispatch_queue_t sampleQueue;
@property (nonatomic, strong) dispatch_source_t heartbeat;
@property (nonatomic, strong) dispatch_semaphore_t cgdsStoppedSem;
@property (nonatomic, assign) int audioOnly;
@property (nonatomic, assign) float *interleaveBuf;
@property (nonatomic, assign) size_t interleaveCap;
- (void)stopAndClose;
- (BOOL)shouldEncodeSampleAtPTS90k:(int64_t)nowPTS90k;
- (void)encodePixelBuffer:(CVPixelBufferRef)img backingSurface:(IOSurfaceRef)surface forceKey:(BOOL)forceKey isHeartbeat:(BOOL)isHeartbeat;
@end

static void linzhuoVTOutputCallback(
    void *outputCallbackRefCon,
    void *sourceFrameRefCon,
    OSStatus status,
    VTEncodeInfoFlags infoFlags,
    CMSampleBufferRef sampleBuffer
) {
    LinzhuoSCKSession *sess = (__bridge LinzhuoSCKSession *)outputCallbackRefCon;
    if (sess) {
        atomic_fetch_sub(&sess->_inFlight, 1);
    }
    if (sourceFrameRefCon != NULL) {
        IOSurfaceRef surf = (IOSurfaceRef)sourceFrameRefCon;
        IOSurfaceDecrementUseCount(surf);
        CFRelease(surf);
    }
    if (status != noErr) {
        if (sess) {
            int expected = 0;
            atomic_compare_exchange_strong(&sess->_vtLastErr, &expected, (int)status);
        }
        return;
    }
    if ((infoFlags & kVTEncodeInfo_FrameDropped) != 0 || !sampleBuffer || !CMSampleBufferDataIsReady(sampleBuffer)) {
        if (sess) {
            uint64_t submitMs = atomic_load(&sess->_lastKeySubmitMs);
            uint64_t emittedMs = atomic_load(&sess->_lastKeyMs);
            if (submitMs > emittedMs) {
                // VideoToolbox dropped a forced recovery keyframe (for example
                // right after a live downward bitrate step); re-arm immediately
                // so the viewer's PLI is never silently swallowed.
                atomic_store(&sess->_lastKeySubmitMs, 0);
                atomic_store(&sess->_keyFramePending, 1);
            }
        }
        return;
    }
    if (!sess || atomic_load(&sess->_stopped)) {
        return;
    }

    // Determine whether this encoded sample is an IDR keyframe.
    BOOL isKey = YES;
    CFArrayRef att = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, false);
    if (att && CFArrayGetCount(att) > 0) {
        CFDictionaryRef dict = (CFDictionaryRef)CFArrayGetValueAtIndex(att, 0);
        if (dict && CFDictionaryContainsKey(dict, kCMSampleAttachmentKey_NotSync)) {
            CFBooleanRef notSync = (CFBooleanRef)CFDictionaryGetValue(dict, kCMSampleAttachmentKey_NotSync);
            if (notSync == kCFBooleanTrue) {
                isKey = NO;
            }
        }
    }

    if (isKey) {
        // Track actual encoder-emitted IDRs so periodic keyframe enforcement
        // never double-fires an extra 4K IDR right after VideoToolbox emits one.
        uint64_t keyNowMs = (uint64_t)([[NSProcessInfo processInfo] systemUptime] * 1000.0);
        atomic_store(&sess->_lastKeyMs, keyNowMs);
        atomic_store(&sess->_lastKeySubmitMs, keyNowMs);
        atomic_store(&sess->_keyFramePending, 0);
    }

    // Extract SPS/PPS parameter sets on keyframes and discover AVCC NAL length size.
    int nalLenSize = 4;
    uint8_t paramBuf[1024];
    size_t paramLen = 0;
    CMFormatDescriptionRef fmt = CMSampleBufferGetFormatDescription(sampleBuffer);
    if (fmt) {
        size_t psCount = 0;
        int hdrLen = 4;
        if (CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fmt, 0, NULL, NULL, &psCount, &hdrLen) == noErr) {
            if (hdrLen >= 1 && hdrLen <= 4) {
                nalLenSize = hdrLen;
            }
            if (isKey) {
                for (size_t i = 0; i < psCount; i++) {
                    const uint8_t *psPtr = NULL;
                    size_t psSize = 0;
                    if (CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fmt, i, &psPtr, &psSize, NULL, NULL) == noErr &&
                        psPtr && psSize > 0 && psSize <= 0xffff && paramLen + 2 + psSize <= sizeof(paramBuf)) {
                        putBE16(paramBuf + paramLen, (uint16_t)psSize);
                        memcpy(paramBuf + paramLen + 2, psPtr, psSize);
                        paramLen += 2 + psSize;
                    }
                }
            }
        }
    }

    CMBlockBufferRef block = CMSampleBufferGetDataBuffer(sampleBuffer);
    if (!block) {
        return;
    }
    size_t totalLen = CMBlockBufferGetDataLength(block);
    if (totalLen == 0 || totalLen > (16 * 1024 * 1024)) {
        return;
    }

    CMTime pts = CMSampleBufferGetPresentationTimeStamp(sampleBuffer);
    uint32_t pts90k = 0;
    if (CMTIME_IS_VALID(pts) && !CMTIME_IS_INDEFINITE(pts)) {
        CMTime scaled = CMTimeConvertScale(pts, 90000, kCMTimeRoundingMethod_Default);
        pts90k = (uint32_t)((uint64_t)scaled.value & 0xffffffffULL);
    } else {
        pts90k = (uint32_t)((uint64_t)([[NSProcessInfo processInfo] systemUptime] * 90000.0) & 0xffffffffULL);
    }

    uint8_t header[16];
    uint32_t flags = ((uint32_t)(nalLenSize & 0xff) << 8) | (isKey ? 1u : 0u);
    putBE32(header + 0, pts90k);
    putBE32(header + 4, flags);
    putBE32(header + 8, (uint32_t)paramLen);
    putBE32(header + 12, (uint32_t)totalLen);

    pthread_mutex_lock(&sess->_writeLock);
    int fd = sess->_pipeFD;
    if (fd >= 0 && !atomic_load(&sess->_stopped)) {
        const uint8_t *avccPtr = NULL;
        size_t lenAtOffset = 0;
        char *rawPtr = NULL;
        if (CMBlockBufferGetDataPointer(block, 0, &lenAtOffset, NULL, &rawPtr) == noErr && rawPtr && lenAtOffset >= totalLen) {
            avccPtr = (const uint8_t *)rawPtr;
        } else {
            if (totalLen > sess->_copyCap) {
                uint8_t *nb = (uint8_t *)realloc(sess->_copyBuf, totalLen);
                if (nb) {
                    sess->_copyBuf = nb;
                    sess->_copyCap = totalLen;
                }
            }
            if (sess->_copyBuf && sess->_copyCap >= totalLen &&
                CMBlockBufferCopyDataBytes(block, 0, totalLen, sess->_copyBuf) == noErr) {
                avccPtr = sess->_copyBuf;
            }
        }
        if (avccPtr) {
            int err = sckWriteAll(fd, header, sizeof(header));
            if (err == 0 && paramLen > 0) {
                err = sckWriteAll(fd, paramBuf, paramLen);
            }
            if (err == 0) {
                err = sckWriteAll(fd, avccPtr, totalLen);
            }
            if (err != 0) {
                atomic_store(&sess->_stopped, 1);
            }
        }
    }
    pthread_mutex_unlock(&sess->_writeLock);
}

@implementation LinzhuoSCKSession

- (instancetype)init {
    self = [super init];
    if (self) {
        atomic_store(&_stopped, 0);
        atomic_store(&_inFlight, 0);
        atomic_store(&_vtLastErr, 0);
        atomic_store(&_keyFramePending, 0);
        atomic_store(&_capFrames, 0);
        atomic_store(&_lastKeyMs, 0);
        atomic_store(&_lastKeySubmitMs, 0);
        pthread_mutex_init(&_writeLock, NULL);
        _pipeFD = -1;
        _vtSession = NULL;
        _cgdsStream = NULL;
        _lastPixelBuf = NULL;
        _lastSurface = NULL;
        _frameCount = 0;
        _lastFrameMs = 0;
        _keyIntervalActiveMs = 3000;
        _keyIntervalIdleMs = 5000;
        _lastPTS90k = 0;
        atomic_store(&_targetFPS, 60);
        _captureFPS = 60;
        _lastFrameGateFPS = 60;
        _nextFramePTS90k = 0;
        _llrcEnabled = 0;
        _maxInFlight = 3;
        _copyBuf = NULL;
        _copyCap = 0;
    }
    return self;
}

- (void)dealloc {
    if (_lastPixelBuf) {
        CVPixelBufferRelease(_lastPixelBuf);
        _lastPixelBuf = NULL;
    }
    if (_lastSurface) {
        IOSurfaceDecrementUseCount(_lastSurface);
        CFRelease(_lastSurface);
        _lastSurface = NULL;
    }
    if (_copyBuf) {
        free(_copyBuf);
        _copyBuf = NULL;
    }
    if (_interleaveBuf) {
        free(_interleaveBuf);
        _interleaveBuf = NULL;
    }
    pthread_mutex_destroy(&_writeLock);
}

- (void)stopAndClose {
    // The Go owner releases the native handle exactly once. A stream or pipe
    // error can already have stopped frame delivery before this cleanup runs.
    atomic_store(&_stopped, 1);
    if (_heartbeat) {
        dispatch_source_cancel(_heartbeat);
        _heartbeat = nil;
    }
    if (@available(macOS 12.3, *)) {
        SCStream *s = (SCStream *)_stream;
        _stream = nil;
        if (s) {
            dispatch_semaphore_t sem = dispatch_semaphore_create(0);
            [s stopCaptureWithCompletionHandler:^(NSError * _Nullable error) {
                (void)error;
                dispatch_semaphore_signal(sem);
            }];
            dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(2 * NSEC_PER_SEC)));
        }
    }
    if (_cgdsStream) {
        LinzhuoCGDSRef cs = _cgdsStream;
        _cgdsStream = NULL;
        if (g_cgds.stop) {
            g_cgds.stop(cs);
        }
        if (_cgdsStoppedSem) {
            dispatch_semaphore_wait(_cgdsStoppedSem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(2 * NSEC_PER_SEC)));
        }
        CFRelease(cs);
    }
    // Wait for any in-flight sampleQueue encode work before completing/invalidating VTCompressionSession.
    if (_sampleQueue) {
        dispatch_sync(_sampleQueue, ^{});
    }
    if (_vtSession) {
        VTCompressionSessionCompleteFrames(_vtSession, kCMTimeInvalid);
        VTCompressionSessionInvalidate(_vtSession);
        CFRelease(_vtSession);
        _vtSession = NULL;
    }
    pthread_mutex_lock(&_writeLock);
    if (_pipeFD >= 0) {
        close(_pipeFD);
        _pipeFD = -1;
    }
    pthread_mutex_unlock(&_writeLock);
    if (_lastPixelBuf) {
        CVPixelBufferRelease(_lastPixelBuf);
        _lastPixelBuf = NULL;
    }
    if (_lastSurface) {
        IOSurfaceDecrementUseCount(_lastSurface);
        CFRelease(_lastSurface);
        _lastSurface = NULL;
    }
}

- (void)stream:(SCStream *)stream didStopWithError:(NSError *)error API_AVAILABLE(macos(12.3)) {
    (void)stream;
    (void)error;
    if (!atomic_exchange(&_stopped, 1)) {
        pthread_mutex_lock(&_writeLock);
        if (_pipeFD >= 0) {
            close(_pipeFD);
            _pipeFD = -1;
        }
        pthread_mutex_unlock(&_writeLock);
    }
}

- (void)encodePixelBuffer:(CVPixelBufferRef)img backingSurface:(IOSurfaceRef)surface forceKey:(BOOL)forceKey isHeartbeat:(BOOL)isHeartbeat {
    if (!img || !_vtSession || atomic_load(&_stopped)) {
        return;
    }
    // Drop unencoded frames cleanly if VideoToolbox already has enough frames
    // in flight so encoder backpressure never builds multi-frame latency.
    int maxIF = _maxInFlight > 0 ? _maxInFlight : 2;
    if (!forceKey && atomic_load(&_inFlight) >= maxIF) {
        return;
    }
    double uptime = [[NSProcessInfo processInfo] systemUptime];
    uint64_t nowMs = (uint64_t)(uptime * 1000.0);
    uint64_t lastKeyMs = atomic_load(&_lastKeyMs);
    uint64_t lastSubmitMs = atomic_load(&_lastKeySubmitMs);
    BOOL keyInFlight = (lastSubmitMs > lastKeyMs) && (nowMs >= lastSubmitMs) && (nowMs - lastSubmitMs < 250);
    // Honor RTCP PLI/FIR on-demand keyframe requests (rate-limited to >=1000ms
    // after an actually emitted IDR so repeated PLIs during a Wi-Fi stall do
    // not emit back-to-back IDR bursts, while dropped IDRs retry immediately).
    if (!forceKey && !keyInFlight && atomic_load(&_keyFramePending) != 0) {
        if (lastKeyMs == 0 || (nowMs >= lastKeyMs && nowMs - lastKeyMs >= 1000)) {
            atomic_store(&_keyFramePending, 0);
            forceKey = YES;
        }
    }
    // Low-latency rate control uses infinite GOP on Apple Silicon unless an
    // explicit keyframe is requested, so enforce periodic IDRs here too.
    uint64_t keyIntervalMs = isHeartbeat
        ? (_keyIntervalIdleMs > 0 ? _keyIntervalIdleMs : 5000)
        : (_keyIntervalActiveMs > 0 ? _keyIntervalActiveMs : 3000);
    if (!forceKey && !keyInFlight && _llrcEnabled && (lastKeyMs == 0 || (nowMs >= lastKeyMs && nowMs - lastKeyMs >= keyIntervalMs))) {
        forceKey = YES;
    }
    int64_t pts90k = (int64_t)(uptime * 90000.0);
    if (pts90k <= _lastPTS90k) {
        pts90k = _lastPTS90k + 1;
    }
    _lastPTS90k = pts90k;
    int fps = atomic_load(&_targetFPS);
    if (fps <= 0) {
        fps = 60;
    }
    CMTime pts = CMTimeMake(pts90k, 90000);
    CMTime dur = CMTimeMake(90000 / fps, 90000);
    void *refCon = NULL;
    if (surface != NULL) {
        CFRetain(surface);
        IOSurfaceIncrementUseCount(surface);
        refCon = (void *)surface;
    }
    atomic_fetch_add(&_inFlight, 1);
    OSStatus encSt;
    if (forceKey) {
        NSDictionary *d = @{ (__bridge NSString *)kVTEncodeFrameOptionKey_ForceKeyFrame : @YES };
        encSt = VTCompressionSessionEncodeFrame(_vtSession, img, pts, dur, (__bridge CFDictionaryRef)d, refCon, NULL);
    } else {
        encSt = VTCompressionSessionEncodeFrame(_vtSession, img, pts, dur, NULL, refCon, NULL);
    }
    if (encSt != noErr) {
        atomic_fetch_sub(&_inFlight, 1);
        int expected = 0;
        atomic_compare_exchange_strong(&_vtLastErr, &expected, (int)encSt);
        if (forceKey) {
            atomic_store(&_keyFramePending, 1);
        }
        if (surface != NULL) {
            IOSurfaceDecrementUseCount(surface);
            CFRelease(surface);
        }
        return;
    }
    _frameCount++;
    _lastFrameMs = nowMs;
    if (forceKey) {
        atomic_store(&_lastKeySubmitMs, nowMs);
    }
}

- (BOOL)shouldEncodeSampleAtPTS90k:(int64_t)nowPTS90k {
    int fps = atomic_load(&_targetFPS);
    if (fps <= 0) {
        fps = 60;
    }
    if (_lastFrameGateFPS != fps) {
        _lastFrameGateFPS = fps;
        _nextFramePTS90k = 0;
        // Never set ExpectedFrameRate under LowLatencyRateControl: Apple's LLRC
        // rate controller drops alternating frames (kVTEncodeInfo_FrameDropped)
        // when ExpectedFrameRate is combined with real-time VFR desktop timestamps.
        if (!_llrcEnabled && _vtSession) {
            VTSessionSetProperty(_vtSession, kVTCompressionPropertyKey_ExpectedFrameRate,
                                 (__bridge CFNumberRef)@(fps));
        }
    }
    if (fps < _captureFPS && _frameCount > 0) {
        int64_t period = 90000 / fps;
        int64_t tolerance = 90000 / (_captureFPS * 6);
        if (_nextFramePTS90k != 0 && nowPTS90k + tolerance < _nextFramePTS90k) {
            return NO;
        }
        // Preserve cadence with small capture jitter. After a missed period,
        // rebase the deadline instead of trying to catch up.
        if (_nextFramePTS90k == 0 || nowPTS90k >= _nextFramePTS90k + period) {
            _nextFramePTS90k = nowPTS90k;
        }
        _nextFramePTS90k += period;
    }
    return YES;
}

- (void)stream:(SCStream *)stream didOutputSampleBuffer:(CMSampleBufferRef)sampleBuffer ofType:(SCStreamOutputType)type API_AVAILABLE(macos(12.3)) {
    (void)stream;
    if (atomic_load(&_stopped) || !CMSampleBufferIsValid(sampleBuffer) || !CMSampleBufferDataIsReady(sampleBuffer)) {
        return;
    }

    if (_audioOnly) {
        if (@available(macOS 13.0, *)) {
            // SCStreamOutputTypeAudio == 1
            if ((NSInteger)type != 1) {
                return;
            }
            CMFormatDescriptionRef fmtDesc = CMSampleBufferGetFormatDescription(sampleBuffer);
            if (!fmtDesc) {
                return;
            }
            const AudioStreamBasicDescription *asbd = CMAudioFormatDescriptionGetStreamBasicDescription(fmtDesc);
            if (!asbd || asbd->mBitsPerChannel != 32 || (asbd->mFormatFlags & kAudioFormatFlagIsFloat) == 0) {
                return;
            }
            size_t ablSize = 0;
            OSStatus st = CMSampleBufferGetAudioBufferListWithRetainedBlockBuffer(
                sampleBuffer, &ablSize, NULL, 0, NULL, NULL, 0, NULL);
            if (st != noErr || ablSize == 0) {
                return;
            }
            AudioBufferList *abl = (AudioBufferList *)malloc(ablSize);
            if (!abl) {
                return;
            }
            CMBlockBufferRef blockBuf = NULL;
            st = CMSampleBufferGetAudioBufferListWithRetainedBlockBuffer(
                sampleBuffer, NULL, abl, ablSize, NULL, NULL,
                kCMSampleBufferFlag_AudioBufferList_Assure16ByteAlignment, &blockBuf);
            if (st == noErr && abl->mNumberBuffers > 0) {
                pthread_mutex_lock(&_writeLock);
                int fd = _pipeFD;
                if (fd >= 0 && !atomic_load(&_stopped)) {
                    int nonInterleaved = (asbd->mFormatFlags & kAudioFormatFlagIsNonInterleaved) != 0;
                    if (nonInterleaved && abl->mNumberBuffers >= 2) {
                        const float *left = (const float *)abl->mBuffers[0].mData;
                        const float *right = (const float *)abl->mBuffers[1].mData;
                        size_t frames = abl->mBuffers[0].mDataByteSize / sizeof(float);
                        size_t rightFrames = abl->mBuffers[1].mDataByteSize / sizeof(float);
                        if (rightFrames < frames) {
                            frames = rightFrames;
                        }
                        if (left && right && frames > 0) {
                            size_t need = frames * 2;
                            if (need > _interleaveCap) {
                                float *nb = (float *)realloc(_interleaveBuf, need * sizeof(float));
                                if (nb) {
                                    _interleaveBuf = nb;
                                    _interleaveCap = need;
                                }
                            }
                            if (_interleaveBuf && _interleaveCap >= need) {
                                for (size_t i = 0; i < frames; i++) {
                                    _interleaveBuf[i * 2] = left[i];
                                    _interleaveBuf[i * 2 + 1] = right[i];
                                }
                                if (sckWriteAll(fd, (const uint8_t *)_interleaveBuf, need * sizeof(float)) != 0) {
                                    atomic_store(&_stopped, 1);
                                }
                            }
                        }
                    } else if (abl->mBuffers[0].mData && abl->mBuffers[0].mDataByteSize > 0) {
                        if (asbd->mChannelsPerFrame == 1) {
                            const float *mono = (const float *)abl->mBuffers[0].mData;
                            size_t frames = abl->mBuffers[0].mDataByteSize / sizeof(float);
                            size_t need = frames * 2;
                            if (need > _interleaveCap) {
                                float *nb = (float *)realloc(_interleaveBuf, need * sizeof(float));
                                if (nb) {
                                    _interleaveBuf = nb;
                                    _interleaveCap = need;
                                }
                            }
                            if (_interleaveBuf && _interleaveCap >= need) {
                                for (size_t i = 0; i < frames; i++) {
                                    _interleaveBuf[i * 2] = mono[i];
                                    _interleaveBuf[i * 2 + 1] = mono[i];
                                }
                                if (sckWriteAll(fd, (const uint8_t *)_interleaveBuf, need * sizeof(float)) != 0) {
                                    atomic_store(&_stopped, 1);
                                }
                            }
                        } else {
                            if (sckWriteAll(fd, (const uint8_t *)abl->mBuffers[0].mData, abl->mBuffers[0].mDataByteSize) != 0) {
                                atomic_store(&_stopped, 1);
                            }
                        }
                    }
                }
                pthread_mutex_unlock(&_writeLock);
            }
            if (blockBuf) {
                CFRelease(blockBuf);
            }
            free(abl);
        }
        return;
    }

    if (type != SCStreamOutputTypeScreen) {
        return;
    }
    CFArrayRef attachments = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, false);
    if (attachments && CFArrayGetCount(attachments) > 0) {
        NSDictionary *dict = (__bridge NSDictionary *)CFArrayGetValueAtIndex(attachments, 0);
        NSNumber *statusNum = dict[sckFrameInfoStatusKey()];
        if (statusNum) {
            NSInteger stVal = statusNum.integerValue;
            if (stVal == SCFrameStatusBlank || stVal == SCFrameStatusSuspended || stVal == SCFrameStatusStopped) {
                return;
            }
        }
    }
    CVImageBufferRef img = CMSampleBufferGetImageBuffer(sampleBuffer);
    if (!img) {
        return;
    }
    // Retain GPU IOSurface pixel buffer directly (zero CPU copy) for static-screen heartbeat.
    atomic_fetch_add(&_capFrames, 1);
    CVPixelBufferRef prev = _lastPixelBuf;
    _lastPixelBuf = CVPixelBufferRetain(img);
    if (prev) {
        CVPixelBufferRelease(prev);
    }
    CMTime samplePTS = CMSampleBufferGetPresentationTimeStamp(sampleBuffer);
    int64_t nowPTS90k = CMTIME_IS_NUMERIC(samplePTS)
        ? CMTimeConvertScale(samplePTS, 90000, kCMTimeRoundingMethod_Default).value
        : (int64_t)([[NSProcessInfo processInfo] systemUptime] * 90000.0);
    if (atomic_load(&_keyFramePending) == 0 && ![self shouldEncodeSampleAtPTS90k:nowPTS90k]) {
        return;
    }
    BOOL forceKey = (_frameCount == 0);
    [self encodePixelBuffer:img backingSurface:NULL forceKey:forceKey isHeartbeat:NO];
}

@end

static VTCompressionSessionRef linzhuoCreateVTSession(
    LinzhuoSCKSession *sess, size_t outW, size_t outH, int fps, int bitrateKbps, int profileCode, char **errOut
) {
    VTCompressionSessionRef vtSession = NULL;
    OSStatus vtSt = -1;
    int llrcEnabled = 0;
    // Prefer zero-frame-delay LowLatencyRateControl (macOS 11.3+) so hardware
    // encoders (especially Intel QuickSync) emit every frame immediately (~10ms)
    // instead of buffering 1 frame until the next frame arrives.
    if (@available(macOS 11.3, *)) {
        NSDictionary *llrcSpec = @{
            (__bridge NSString *)kVTVideoEncoderSpecification_EnableHardwareAcceleratedVideoEncoder : @YES,
            (__bridge NSString *)kVTVideoEncoderSpecification_EnableLowLatencyRateControl : @YES,
        };
        vtSt = VTCompressionSessionCreate(
            kCFAllocatorDefault,
            (int32_t)outW,
            (int32_t)outH,
            kCMVideoCodecType_H264,
            (__bridge CFDictionaryRef)llrcSpec,
            NULL,
            NULL,
            linzhuoVTOutputCallback,
            (__bridge void *)sess,
            &vtSession
        );
        if (vtSt == noErr && vtSession) {
            llrcEnabled = 1;
        }
    }
    if (!vtSession) {
        NSDictionary *encSpec = @{
            (__bridge NSString *)kVTVideoEncoderSpecification_EnableHardwareAcceleratedVideoEncoder : @YES,
        };
        vtSt = VTCompressionSessionCreate(
            kCFAllocatorDefault,
            (int32_t)outW,
            (int32_t)outH,
            kCMVideoCodecType_H264,
            (__bridge CFDictionaryRef)encSpec,
            NULL,
            NULL,
            linzhuoVTOutputCallback,
            (__bridge void *)sess,
            &vtSession
        );
    }
    if (vtSt != noErr || !vtSession) {
        char msgBuf[128];
        snprintf(msgBuf, sizeof(msgBuf), "VideoToolbox 创建硬件编码器失败 (OSStatus=%d)", (int)vtSt);
        *errOut = strdup(msgBuf);
        return NULL;
    }
    sess->_llrcEnabled = llrcEnabled;
    // Allow 3 in-flight frames at 2.5K/4K (or when non-LLRC holds 1 buffered frame)
    // so hardware pipelines sustain 50-60 fps without artificial half-rate drops.
    sess->_maxInFlight = (!llrcEnabled || outW >= 2560 || outH >= 1440) ? 3 : 2;

    // Ultra-low-latency real-time H.264 configuration (0 B-frames, prioritize speed, 2s GOP).
    VTSessionSetProperty(vtSession, kVTCompressionPropertyKey_RealTime, kCFBooleanTrue);
    VTSessionSetProperty(vtSession, kVTCompressionPropertyKey_AllowFrameReordering, kCFBooleanFalse);
    VTSessionSetProperty(vtSession, kVTCompressionPropertyKey_AllowOpenGOP, kCFBooleanFalse);
    if (@available(macOS 11.0, *)) {
        VTSessionSetProperty(vtSession, kVTCompressionPropertyKey_PrioritizeEncodingSpeedOverQuality, kCFBooleanTrue);
    }
    int32_t zeroDelay = 0;
    CFNumberRef delayNum = CFNumberCreate(kCFAllocatorDefault, kCFNumberSInt32Type, &zeroDelay);
    if (delayNum) {
        OSStatus delaySt = VTSessionSetProperty(vtSession, kVTCompressionPropertyKey_MaxFrameDelayCount, delayNum);
        CFRelease(delayNum);
        if (delaySt != noErr) {
            int32_t oneDelay = 1;
            CFNumberRef oneNum = CFNumberCreate(kCFAllocatorDefault, kCFNumberSInt32Type, &oneDelay);
            if (oneNum) {
                VTSessionSetProperty(vtSession, kVTCompressionPropertyKey_MaxFrameDelayCount, oneNum);
                CFRelease(oneNum);
            }
        }
    }
    CFStringRef prof = kVTProfileLevel_H264_Main_AutoLevel;
    if (profileCode == 0) {
        prof = kVTProfileLevel_H264_Baseline_AutoLevel;
    } else if (profileCode == 2) {
        prof = kVTProfileLevel_H264_High_AutoLevel;
    }
    VTSessionSetProperty(vtSession, kVTCompressionPropertyKey_ProfileLevel, prof);

    // WebRTC is an interactive 1:1 link with RTCP PLI/FIR on-demand keyframe
    // recovery. Avoid periodic 3-5s 4K/2.5K IDR bursts (200-400 packets each)
    // which inflate Chromium's jitter buffer (jbMin ~85ms) and cause periodic hitches.
    int gopSec = (outW >= 2560 || outH >= 1440) ? 60 : 15;
    sess->_keyIntervalActiveMs = (uint64_t)gopSec * 1000ULL;
    sess->_keyIntervalIdleMs = (uint64_t)gopSec * 1000ULL;
    int32_t gop = fps * gopSec;
    if (gop < 60) gop = 60;
    if (gop > 3600) gop = 3600;
    CFNumberRef gopNum = CFNumberCreate(kCFAllocatorDefault, kCFNumberSInt32Type, &gop);
    if (gopNum) {
        VTSessionSetProperty(vtSession, kVTCompressionPropertyKey_MaxKeyFrameInterval, gopNum);
        CFRelease(gopNum);
    }
    double gopDur = (double)gopSec;
    CFNumberRef gopDurNum = CFNumberCreate(kCFAllocatorDefault, kCFNumberDoubleType, &gopDur);
    if (gopDurNum) {
        VTSessionSetProperty(vtSession, kVTCompressionPropertyKey_MaxKeyFrameIntervalDuration, gopDurNum);
        CFRelease(gopDurNum);
    }
    // Do not set ExpectedFrameRate under LowLatencyRateControl: Apple's LLRC
    // rate controller drops alternating frames (kVTEncodeInfo_FrameDropped) when
    // ExpectedFrameRate is combined with real-time VFR desktop timestamps.
    if (!llrcEnabled) {
        int32_t fps32 = fps;
        CFNumberRef fpsNum = CFNumberCreate(kCFAllocatorDefault, kCFNumberSInt32Type, &fps32);
        if (fpsNum) {
            VTSessionSetProperty(vtSession, kVTCompressionPropertyKey_ExpectedFrameRate, fpsNum);
            CFRelease(fpsNum);
        }
    }
    if (linzhuoVTSetAverageBitrate(vtSession, bitrateKbps) == noErr) {
        sess->_bitrateKbps = bitrateKbps;
    }
    linzhuoVTSetDataRateLimit(vtSession, bitrateKbps);

    vtSt = VTCompressionSessionPrepareToEncodeFrames(vtSession);
    if (vtSt != noErr) {
        VTCompressionSessionInvalidate(vtSession);
        CFRelease(vtSession);
        char msgBuf[128];
        snprintf(msgBuf, sizeof(msgBuf), "VideoToolbox 初始化编码会话失败 (OSStatus=%d)", (int)vtSt);
        *errOut = strdup(msgBuf);
        return NULL;
    }
    return vtSession;
}

static void linzhuoAttachHeartbeat(LinzhuoSCKSession *sess) {
    // Keep static desktop refresh at ~120ms (~8.3 fps, tiny skip P-frames) so
    // Chromium WebRTC does not trigger false 150ms video-freeze alerts on idle
    // transitions while consuming negligible LAN bandwidth.
    dispatch_source_t timer = dispatch_source_create(DISPATCH_SOURCE_TYPE_TIMER, 0, 0, sess.sampleQueue);
    dispatch_source_set_timer(timer,
        dispatch_time(DISPATCH_TIME_NOW, (int64_t)(120 * NSEC_PER_MSEC)),
        (uint64_t)(120 * NSEC_PER_MSEC),
        (uint64_t)(15 * NSEC_PER_MSEC));
    __weak LinzhuoSCKSession *weakSess = sess;
    dispatch_source_set_event_handler(timer, ^{
        LinzhuoSCKSession *s = weakSess;
        if (!s || atomic_load(&s->_stopped) || !s->_lastPixelBuf) {
            return;
        }
        uint64_t nowMs = (uint64_t)([[NSProcessInfo processInfo] systemUptime] * 1000.0);
        BOOL wantKey = (atomic_load(&s->_keyFramePending) != 0);
        if (wantKey || (nowMs >= s->_lastFrameMs && nowMs - s->_lastFrameMs >= 115)) {
            [s encodePixelBuffer:s->_lastPixelBuf backingSurface:s->_lastSurface forceKey:NO isHeartbeat:YES];
        }
    });
    sess.heartbeat = timer;
    dispatch_resume(timer);
}

static char* copyNSErrorMessage(NSError *err, const char *fallback) {
    if (err && err.localizedDescription) {
        const char *u = [err.localizedDescription UTF8String];
        if (u && *u) {
            return strdup(u);
        }
    }
    return strdup(fallback);
}

static uintptr_t linzhuoSCKStartVideo(
    int displayIdx, int maxW, int maxH, int fps, int captureFPS, int bitrateKbps, int profileCode,
    int pipeFD, int *actualW, int *actualH, uintptr_t *failedHandle, char **errOut
) {
    *errOut = NULL;
    *failedHandle = 0;
    if (@available(macOS 12.3, *)) {
        if (!ensureSCKLoaded()) {
            *errOut = strdup("ScreenCaptureKit 不可用");
            return 0;
        }
        @autoreleasepool {
            __block SCShareableContent *content = nil;
            __block NSError *contentErr = nil;
            dispatch_semaphore_t sem = dispatch_semaphore_create(0);
            Class clsShareable = NSClassFromString(@"SCShareableContent");
            [(id)clsShareable getShareableContentExcludingDesktopWindows:NO
                                                     onScreenWindowsOnly:YES
                                                       completionHandler:^(SCShareableContent *c, NSError *e) {
                content = c;
                contentErr = e;
                dispatch_semaphore_signal(sem);
            }];
            if (dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(5 * NSEC_PER_SEC))) != 0) {
                *errOut = strdup("ScreenCaptureKit 获取屏幕列表超时");
                return 0;
            }
            if (contentErr || !content || content.displays.count == 0) {
                *errOut = copyNSErrorMessage(contentErr, "未检测到可用显示器或缺少屏幕录制权限");
                return 0;
            }

            SCDisplay *target = content.displays[0];
            if (displayIdx == 0) {
                CGDirectDisplayID mainID = CGMainDisplayID();
                for (SCDisplay *d in content.displays) {
                    if (d.displayID == mainID) {
                        target = d;
                        break;
                    }
                }
            } else if (displayIdx > 0 && (NSUInteger)displayIdx < content.displays.count) {
                target = content.displays[(NSUInteger)displayIdx];
            }

            // Compute Retina-aware output dimensions capped to maxW x maxH, width 16px-aligned.
            size_t srcW = (size_t)target.width;
            size_t srcH = (size_t)target.height;
            CGDisplayModeRef mode = CGDisplayCopyDisplayMode(target.displayID);
            if (mode) {
                size_t pw = CGDisplayModeGetPixelWidth(mode);
                size_t ph = CGDisplayModeGetPixelHeight(mode);
                CGDisplayModeRelease(mode);
                if (pw > 0 && ph > 0) {
                    srcW = pw;
                    srcH = ph;
                }
            }
            size_t outW = 0, outH = 0;
            linzhuoCalcScaledSize(srcW, srcH, maxW, maxH, &outW, &outH);
            if (fps <= 0) fps = 30;
            if (captureFPS < fps) captureFPS = fps;
            if (bitrateKbps < sckMinimumBitrateKbps) bitrateKbps = 2000;

            LinzhuoSCKSession *sess = [[LinzhuoSCKSession alloc] init];
            atomic_store(&sess->_targetFPS, fps);
            sess->_lastFrameGateFPS = fps;
            sess->_captureFPS = captureFPS;
            sess.audioOnly = 0;

            VTCompressionSessionRef vtSession = linzhuoCreateVTSession(sess, outW, outH, fps, bitrateKbps, profileCode, errOut);
            if (!vtSession) {
                return 0;
            }
            sess->_vtSession = vtSession;

            Class clsFilter = NSClassFromString(@"SCContentFilter");
            Class clsCfg = NSClassFromString(@"SCStreamConfiguration");
            SCContentFilter *filter = [(SCContentFilter *)[clsFilter alloc] initWithDisplay:target excludingWindows:@[]];
            sess->_captureDisplay = target.displayID;
            SCStreamConfiguration *cfg = [[clsCfg alloc] init];
            cfg.width = outW;
            cfg.height = outH;
            cfg.scalesToFit = YES;
            cfg.pixelFormat = kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange;
            cfg.minimumFrameInterval = CMTimeMake(1, captureFPS);
            cfg.showsCursor = YES;
            cfg.queueDepth = 3;

            dispatch_queue_attr_t qAttr = dispatch_queue_attr_make_with_qos_class(DISPATCH_QUEUE_SERIAL, QOS_CLASS_USER_INTERACTIVE, 0);
            sess.sampleQueue = dispatch_queue_create("cn.zj-ai.linzhuo.sck.video", qAttr);

            Class clsStream = NSClassFromString(@"SCStream");
            SCStream *stream = [(SCStream *)[clsStream alloc] initWithFilter:filter configuration:cfg delegate:sess];
            NSError *addErr = nil;
            if (![stream addStreamOutput:sess type:SCStreamOutputTypeScreen sampleHandlerQueue:sess.sampleQueue error:&addErr]) {
                VTCompressionSessionInvalidate(vtSession);
                CFRelease(vtSession);
                sess->_vtSession = NULL;
                *errOut = copyNSErrorMessage(addErr, "无法添加 ScreenCaptureKit 视频输出");
                return 0;
            }
            sess.stream = stream;
            sess->_pipeFD = pipeFD;

            __block NSError *startErr = nil;
            dispatch_semaphore_t startSem = dispatch_semaphore_create(0);
            [stream startCaptureWithCompletionHandler:^(NSError * _Nullable e) {
                startErr = e;
                dispatch_semaphore_signal(startSem);
            }];
            if (dispatch_semaphore_wait(startSem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(5 * NSEC_PER_SEC))) != 0) {
                *errOut = strdup("ScreenCaptureKit 启动超时");
                // Capture callbacks may already be running. Hand the session
                // to Go so it can close the reader before stopping callbacks.
                *failedHandle = (uintptr_t)CFBridgingRetain(sess);
                return 0;
            }
            if (startErr) {
                *errOut = copyNSErrorMessage(startErr, "ScreenCaptureKit 启动失败（请确认已允许屏幕录制权限）");
                *failedHandle = (uintptr_t)CFBridgingRetain(sess);
                return 0;
            }

            // Re-encode the retained GPU pixel buffer every 400ms on completely static desktops
            // (zero CPU copy) so stallTimeout never triggers while static-screen bitrate stays minimal.
            linzhuoAttachHeartbeat(sess);

            *actualW = (int)outW;
            *actualH = (int)outH;
            return (uintptr_t)CFBridgingRetain(sess);
        }
    }
    *errOut = strdup("ScreenCaptureKit requires macOS 12.3+");
    return 0;
}

// The caller holds the stream lease through this call. Keep completions
// self-contained so a late OS reply never refers to Go or a released session.
static int lzCurtainCaptureValid(uintptr_t handle, uint32_t display) {
    if (@available(macOS 13.0, *)) {
        if (!handle || !ensureSCKLoaded()) return 0;
        LinzhuoSCKSession *sess = (__bridge LinzhuoSCKSession *)(void *)handle;
        return !atomic_load(&sess->_stopped) && !sess.audioOnly && sess.stream &&
               sess->_captureDisplay == CGMainDisplayID() &&
               (!display || display == sess->_captureDisplay);
    }
    return 0;
}

static int lzCurtainFilter(uintptr_t handle, uint32_t display, uint32_t panel, uint32_t button) {
    if (@available(macOS 13.0, *)) {
        @autoreleasepool {
            if (!display || !panel || !button || panel == button ||
                !lzCurtainCaptureValid(handle, display)) return 0;
            LinzhuoSCKSession *sess = (__bridge LinzhuoSCKSession *)(void *)handle;
            SCStream *stream = (SCStream *)sess.stream;
            __block SCShareableContent *content = nil;
            dispatch_semaphore_t listed = dispatch_semaphore_create(0);
            Class cls = NSClassFromString(@"SCShareableContent");
            [(id)cls getShareableContentExcludingDesktopWindows:YES onScreenWindowsOnly:YES
                completionHandler:^(SCShareableContent *c, NSError *err) {
                    if (!err) content = c;
                    dispatch_semaphore_signal(listed);
                }];
            if (dispatch_semaphore_wait(listed, dispatch_time(DISPATCH_TIME_NOW, NSEC_PER_SEC)) ||
                content.displays.count != 1 || content.displays[0].displayID != display) return 0;
            SCWindow *cover = nil, *exit = nil;
            for (SCWindow *w in content.windows) {
                if (w.owningApplication.processID != getpid() || !w.onScreen) continue;
                if (w.windowID == panel) cover = w;
                if (w.windowID == button) exit = w;
            }
            if (!cover || !exit || !lzCurtainCaptureValid(handle, display)) return 0;
            Class filterClass = NSClassFromString(@"SCContentFilter");
            SCContentFilter *filter = [(SCContentFilter *)[filterClass alloc]
                initWithDisplay:content.displays[0] excludingWindows:@[cover,exit]];
            if (!filter) return 0;
            __block BOOL ok = NO;
            dispatch_semaphore_t applied = dispatch_semaphore_create(0);
            [stream updateContentFilter:filter completionHandler:^(NSError *err) {
                ok = (err == nil);
                dispatch_semaphore_signal(applied);
            }];
            if (dispatch_semaphore_wait(applied, dispatch_time(DISPATCH_TIME_NOW, NSEC_PER_SEC)) || !ok) return 0;
            // A cached heartbeat from before the change cannot confirm it.
            uint64_t baseline = atomic_load(&sess->_capFrames);
            atomic_store(&sess->_keyFramePending, 1);
            for (int i = 0; i < 60 && lzCurtainCaptureValid(handle, display); i++) {
                if (atomic_load(&sess->_capFrames) != baseline) return 1;
                usleep(20000);
            }
        }
    }
    return 0;
}

static uintptr_t linzhuoCGDSStartVideo(
    int displayIdx, int maxW, int maxH, int fps, int captureFPS, int bitrateKbps, int profileCode,
    int pipeFD, int *actualW, int *actualH, uintptr_t *failedHandle, char **errOut
) {
    *errOut = NULL;
    *failedHandle = 0;
    if (!linzhuoCGDSVideoSupported()) {
        *errOut = strdup("CGDisplayStream 不可用");
        return 0;
    }
    @autoreleasepool {
        CGDirectDisplayID targetID = CGMainDisplayID();
        if (displayIdx > 0) {
            CGDirectDisplayID displays[16];
            uint32_t count = 0;
            if (CGGetActiveDisplayList(16, displays, &count) == kCGErrorSuccess && (uint32_t)displayIdx < count) {
                targetID = displays[displayIdx];
            }
        }
        if (targetID == kCGNullDirectDisplay) {
            *errOut = strdup("未检测到可用的 macOS 显示器");
            return 0;
        }

        size_t srcW = CGDisplayPixelsWide(targetID);
        size_t srcH = CGDisplayPixelsHigh(targetID);
        CGDisplayModeRef mode = CGDisplayCopyDisplayMode(targetID);
        if (mode) {
            size_t pw = CGDisplayModeGetPixelWidth(mode);
            size_t ph = CGDisplayModeGetPixelHeight(mode);
            CGDisplayModeRelease(mode);
            if (pw > 0 && ph > 0) {
                srcW = pw;
                srcH = ph;
            }
        }
        if (srcW == 0 || srcH == 0) {
            *errOut = strdup("无法读取 macOS 显示器像素尺寸");
            return 0;
        }
        size_t outW = 0, outH = 0;
        linzhuoCalcScaledSize(srcW, srcH, maxW, maxH, &outW, &outH);
        if (fps <= 0) fps = 30;
        if (captureFPS < fps) captureFPS = fps;
        if (bitrateKbps < sckMinimumBitrateKbps) bitrateKbps = 2000;

        LinzhuoSCKSession *sess = [[LinzhuoSCKSession alloc] init];
        atomic_store(&sess->_targetFPS, fps);
        sess->_lastFrameGateFPS = fps;
        sess->_captureFPS = captureFPS;
        sess.audioOnly = 0;
        sess.cgdsStoppedSem = dispatch_semaphore_create(0);

        VTCompressionSessionRef vtSession = linzhuoCreateVTSession(sess, outW, outH, fps, bitrateKbps, profileCode, errOut);
        if (!vtSession) {
            return 0;
        }
        sess->_vtSession = vtSession;

        dispatch_queue_attr_t qAttr = dispatch_queue_attr_make_with_qos_class(DISPATCH_QUEUE_SERIAL, QOS_CLASS_USER_INTERACTIVE, 0);
        sess.sampleQueue = dispatch_queue_create("cn.zj-ai.linzhuo.cgds.video", qAttr);
        sess->_pipeFD = pipeFD;

        __weak LinzhuoSCKSession *weakSess = sess;
        dispatch_semaphore_t stoppedSem = sess.cgdsStoppedSem;
        LinzhuoCGDSHandler handler = ^(int32_t status, uint64_t displayTime, IOSurfaceRef frameSurface, const void *updateRef) {
            (void)displayTime;
            (void)updateRef;
            // kCGDisplayStreamFrameStatusStopped == 3
            if (status == 3) {
                dispatch_semaphore_signal(stoppedSem);
                return;
            }
            LinzhuoSCKSession *s = weakSess;
            // kCGDisplayStreamFrameStatusFrameComplete == 0
            if (!s || atomic_load(&s->_stopped) || status != 0 || !frameSurface) {
                return;
            }
            CFRetain(frameSurface);
            IOSurfaceIncrementUseCount(frameSurface);
            CVPixelBufferRef pb = NULL;
            if (CVPixelBufferCreateWithIOSurface(kCFAllocatorDefault, frameSurface, NULL, &pb) != kCVReturnSuccess || !pb) {
                IOSurfaceDecrementUseCount(frameSurface);
                CFRelease(frameSurface);
                return;
            }
            atomic_fetch_add(&s->_capFrames, 1);
            CVPixelBufferRef prevPB = s->_lastPixelBuf;
            IOSurfaceRef prevSurf = s->_lastSurface;
            s->_lastPixelBuf = pb;
            s->_lastSurface = frameSurface;
            if (prevPB) {
                CVPixelBufferRelease(prevPB);
            }
            if (prevSurf) {
                IOSurfaceDecrementUseCount(prevSurf);
                CFRelease(prevSurf);
            }
            int64_t nowPTS90k = (int64_t)([[NSProcessInfo processInfo] systemUptime] * 90000.0);
            if (atomic_load(&s->_keyFramePending) == 0 && ![s shouldEncodeSampleAtPTS90k:nowPTS90k]) {
                return;
            }
            BOOL forceKey = (s->_frameCount == 0);
            [s encodePixelBuffer:pb backingSurface:frameSurface forceKey:forceKey isHeartbeat:NO];
        };

        NSMutableDictionary *props = [NSMutableDictionary dictionary];
        if (g_cgds.keyShowCursor) {
            props[(__bridge NSString *)g_cgds.keyShowCursor] = @YES;
        }
        if (g_cgds.keyPreserveAspect) {
            props[(__bridge NSString *)g_cgds.keyPreserveAspect] = @YES;
        }
        if (g_cgds.keyMinFrameTime) {
            props[(__bridge NSString *)g_cgds.keyMinFrameTime] = @(1.0 / (double)captureFPS);
        }
        if (g_cgds.keyQueueDepth) {
            props[(__bridge NSString *)g_cgds.keyQueueDepth] = @6;
        }
        if (g_cgds.keyYCbCrMatrix && g_cgds.valYCbCr709) {
            props[(__bridge NSString *)g_cgds.keyYCbCrMatrix] = (__bridge id)g_cgds.valYCbCr709;
        }

        LinzhuoCGDSRef cgds = g_cgds.create(
            targetID, outW, outH,
            (int32_t)kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange,
            (__bridge CFDictionaryRef)props,
            sess.sampleQueue,
            handler
        );
        if (!cgds) {
            if (g_cgds.keyYCbCrMatrix) {
                [props removeObjectForKey:(__bridge NSString *)g_cgds.keyYCbCrMatrix];
            }
            cgds = g_cgds.create(
                targetID, outW, outH,
                (int32_t)kCVPixelFormatType_32BGRA,
                (__bridge CFDictionaryRef)props,
                sess.sampleQueue,
                handler
            );
        }
        if (!cgds) {
            VTCompressionSessionInvalidate(vtSession);
            CFRelease(vtSession);
            sess->_vtSession = NULL;
            *errOut = strdup("CGDisplayStream 创建失败（请确认已允许屏幕录制权限）");
            return 0;
        }
        sess->_cgdsStream = cgds;
        CGError startSt = g_cgds.start(cgds);
        if (startSt != kCGErrorSuccess) {
            char msgBuf[128];
            snprintf(msgBuf, sizeof(msgBuf), "CGDisplayStream 启动失败 (CGError=%d)", (int)startSt);
            *errOut = strdup(msgBuf);
            *failedHandle = (uintptr_t)CFBridgingRetain(sess);
            return 0;
        }

        linzhuoAttachHeartbeat(sess);
        *actualW = (int)outW;
        *actualH = (int)outH;
        return (uintptr_t)CFBridgingRetain(sess);
    }
}

typedef struct {
    uint64_t capFrames;
    int vtLastErr;
    int llrc;
} LinzhuoNativeCaptureDiag;

static void linzhuoSCKSetVideoFPS(uintptr_t handle, int fps) {
    if (handle == 0 || fps <= 0) {
        return;
    }
    LinzhuoSCKSession *sess = (__bridge LinzhuoSCKSession *)(void *)handle;
    atomic_store(&sess->_targetFPS, fps);
}

static void linzhuoSCKRequestKeyFrame(uintptr_t handle) {
    if (handle == 0) {
        return;
    }
    LinzhuoSCKSession *sess = (__bridge LinzhuoSCKSession *)(void *)handle;
    atomic_store(&sess->_keyFramePending, 1);
}

static LinzhuoNativeCaptureDiag linzhuoNativeCaptureDiag(uintptr_t handle) {
    LinzhuoNativeCaptureDiag d = {0, 0, 0};
    if (handle == 0) {
        return d;
    }
    LinzhuoSCKSession *sess = (__bridge LinzhuoSCKSession *)(void *)handle;
    d.capFrames = atomic_load(&sess->_capFrames);
    d.vtLastErr = atomic_load(&sess->_vtLastErr);
    d.llrc = sess->_llrcEnabled;
    return d;
}

static uintptr_t linzhuoSCKStartAudio(int pipeFD, uintptr_t *failedHandle, char **errOut) {
    *errOut = NULL;
    *failedHandle = 0;
    if (@available(macOS 13.0, *)) {
        if (!ensureSCKLoaded()) {
            *errOut = strdup("ScreenCaptureKit 不可用");
            return 0;
        }
        @autoreleasepool {
            __block SCShareableContent *content = nil;
            __block NSError *contentErr = nil;
            dispatch_semaphore_t sem = dispatch_semaphore_create(0);
            Class clsShareable = NSClassFromString(@"SCShareableContent");
            [(id)clsShareable getShareableContentExcludingDesktopWindows:NO
                                                     onScreenWindowsOnly:YES
                                                       completionHandler:^(SCShareableContent *c, NSError *e) {
                content = c;
                contentErr = e;
                dispatch_semaphore_signal(sem);
            }];
            if (dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(5 * NSEC_PER_SEC))) != 0) {
                *errOut = strdup("ScreenCaptureKit 音频初始化超时");
                return 0;
            }
            if (contentErr || !content || content.displays.count == 0) {
                *errOut = copyNSErrorMessage(contentErr, "未检测到可用显示器或缺少屏幕录制权限");
                return 0;
            }
            SCDisplay *target = content.displays[0];
            CGDirectDisplayID mainID = CGMainDisplayID();
            for (SCDisplay *d in content.displays) {
                if (d.displayID == mainID) {
                    target = d;
                    break;
                }
            }
            Class clsFilter = NSClassFromString(@"SCContentFilter");
            Class clsCfg = NSClassFromString(@"SCStreamConfiguration");
            SCContentFilter *filter = [(SCContentFilter *)[clsFilter alloc] initWithDisplay:target excludingWindows:@[]];
            SCStreamConfiguration *cfg = [[clsCfg alloc] init];
            cfg.width = 2;
            cfg.height = 2;
            cfg.minimumFrameInterval = CMTimeMake(1, 1);
            cfg.showsCursor = NO;
#if defined(__MAC_13_0) && __MAC_OS_X_VERSION_MAX_ALLOWED >= __MAC_13_0
            cfg.capturesAudio = YES;
            cfg.excludesCurrentProcessAudio = YES;
            cfg.sampleRate = 48000;
            cfg.channelCount = 2;
#else
            ((void (*)(id, SEL, BOOL))objc_msgSend)(cfg, sel_registerName("setCapturesAudio:"), YES);
            ((void (*)(id, SEL, BOOL))objc_msgSend)(cfg, sel_registerName("setExcludesCurrentProcessAudio:"), YES);
            ((void (*)(id, SEL, NSInteger))objc_msgSend)(cfg, sel_registerName("setSampleRate:"), 48000);
            ((void (*)(id, SEL, NSInteger))objc_msgSend)(cfg, sel_registerName("setChannelCount:"), 2);
#endif

            LinzhuoSCKSession *sess = [[LinzhuoSCKSession alloc] init];
            sess.audioOnly = 1;
            sess.sampleQueue = dispatch_queue_create("cn.zj-ai.linzhuo.sck.audio", DISPATCH_QUEUE_SERIAL);

            Class clsStream = NSClassFromString(@"SCStream");
            SCStream *stream = [(SCStream *)[clsStream alloc] initWithFilter:filter configuration:cfg delegate:sess];
            NSError *addErr = nil;
            if (![stream addStreamOutput:sess type:(SCStreamOutputType)1 sampleHandlerQueue:sess.sampleQueue error:&addErr]) {
                *errOut = copyNSErrorMessage(addErr, "无法添加 ScreenCaptureKit 系统声音输出");
                return 0;
            }
            sess.stream = stream;
            sess->_pipeFD = pipeFD;

            __block NSError *startErr = nil;
            dispatch_semaphore_t startSem = dispatch_semaphore_create(0);
            [stream startCaptureWithCompletionHandler:^(NSError * _Nullable e) {
                startErr = e;
                dispatch_semaphore_signal(startSem);
            }];
            if (dispatch_semaphore_wait(startSem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(5 * NSEC_PER_SEC))) != 0) {
                *errOut = strdup("ScreenCaptureKit 音频启动超时");
                *failedHandle = (uintptr_t)CFBridgingRetain(sess);
                return 0;
            }
            if (startErr) {
                *errOut = copyNSErrorMessage(startErr, "ScreenCaptureKit 音频启动失败（请确认已允许屏幕录制权限）");
                *failedHandle = (uintptr_t)CFBridgingRetain(sess);
                return 0;
            }
            return (uintptr_t)CFBridgingRetain(sess);
        }
    }
    *errOut = strdup("macOS 系统声音采集需要 macOS 13.0 或更高版本");
    return 0;
}

typedef struct {
    int active;
    OSStatus average;
    OSStatus limit;
    OSStatus rollback;
} LinzhuoSCKBitrateResult;

static LinzhuoSCKBitrateResult linzhuoSCKSetVideoBitrate(uintptr_t handle, int kbps) {
    __block LinzhuoSCKBitrateResult result = {0};
    if (handle == 0 || kbps < sckMinimumBitrateKbps) {
        return result;
    }
    LinzhuoSCKSession *sess = (__bridge LinzhuoSCKSession *)(void *)handle;
    if (!sess.sampleQueue) {
        return result;
    }
    dispatch_sync(sess.sampleQueue, ^{
        @autoreleasepool {
            if (atomic_load(&sess->_stopped) || !sess->_vtSession) {
                return;
            }
            result.active = 1;
            result.average = linzhuoVTSetAverageBitrate(sess->_vtSession, kbps);
            if (result.average != noErr) {
                return;
            }
            result.limit = linzhuoVTSetDataRateLimit(sess->_vtSession, kbps);
            if (result.limit != noErr) {
                result.rollback = sess->_bitrateKbps > 0
                    ? linzhuoVTSetAverageBitrate(sess->_vtSession, sess->_bitrateKbps)
                    : kVTPropertyNotSupportedErr;
                return;
            }
            sess->_bitrateKbps = kbps;
        }
    });
    return result;
}

static void linzhuoSCKStop(uintptr_t handle) {
    if (handle == 0) {
        return;
    }
    @autoreleasepool {
        LinzhuoSCKSession *sess = (__bridge_transfer LinzhuoSCKSession *)(void *)handle;
        [sess stopAndClose];
    }
}
*/
import "C"

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func sckVideoSupported() bool {
	return C.linzhuoSCKVideoSupported() != 0
}

// SCKCurtainTarget binds one active SCK video stream. Neither a subsequent
// controller nor a replacement encoder may inherit its filter or confirmation.
type SCKCurtainTarget struct {
	ctx    context.Context
	handle uintptr
}

var curtainStreams = struct {
	sync.RWMutex
	live map[*SCKCurtainTarget]bool
}{live: make(map[*SCKCurtainTarget]bool)}

func DarwinCurtainCaptureReady() bool {
	return ActiveSCKCurtainTarget() != nil
}

func ActiveSCKCurtainTarget() *SCKCurtainTarget {
	curtainStreams.RLock()
	defer curtainStreams.RUnlock()
	for t := range curtainStreams.live {
		if t.validLocked() {
			return t
		}
	}
	return nil
}

func (t *SCKCurtainTarget) validLocked() bool {
	return t != nil && len(curtainStreams.live) == 1 && curtainStreams.live[t] &&
		t.ctx.Err() == nil && C.lzCurtainCaptureValid(C.uintptr_t(t.handle), 0) != 0
}

func (t *SCKCurtainTarget) Valid() bool {
	if t == nil || t.ctx.Err() != nil {
		return false
	}
	curtainStreams.RLock()
	defer curtainStreams.RUnlock()
	return t.validLocked()
}

func (t *SCKCurtainTarget) ExcludeCurtain(display, panel, button uint32) bool {
	curtainStreams.RLock()
	defer curtainStreams.RUnlock()
	return t.validLocked() &&
		C.lzCurtainFilter(C.uintptr_t(t.handle), C.uint32_t(display), C.uint32_t(panel), C.uint32_t(button)) != 0 &&
		t.validLocked()
}

func cgdsVideoSupported() bool {
	return C.linzhuoCGDSVideoSupported() != 0
}

func preferCGDisplayStream() bool {
	return C.linzhuoPreferCGDS() != 0
}

func sckAudioSupported() bool {
	return C.linzhuoSCKAudioSupported() != 0
}

type sckAudioStream struct {
	handle    uintptr
	reader    *os.File
	closeOnce sync.Once
}

func openSCKPipe() (*os.File, int, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, -1, err
	}
	fd, err := unix.FcntlInt(w.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	_ = w.Close()
	if err != nil {
		_ = r.Close()
		return nil, -1, err
	}
	// C callbacks use write(2) directly. Closing the Go reader must only
	// return EPIPE, even if a native callback is writing at the same time.
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETNOSIGPIPE, 1); err != nil {
		_ = unix.Close(fd)
		_ = r.Close()
		return nil, -1, fmt.Errorf("disable SIGPIPE on ScreenCaptureKit pipe: %w", err)
	}
	return r, fd, nil
}

func sckStartError(reader *os.File, fd int, handle uintptr, detail *C.char, fallback string) error {
	_ = reader.Close()
	if handle != 0 {
		C.linzhuoSCKStop(C.uintptr_t(handle))
	} else {
		_ = unix.Close(fd)
	}
	if detail != nil {
		defer C.free(unsafe.Pointer(detail))
		return errors.New(C.GoString(detail))
	}
	return errors.New(fallback)
}

func openSCKAudio() (*sckAudioStream, error) {
	r, fd, err := openSCKPipe()
	if err != nil {
		return nil, err
	}
	var cErr *C.char
	var failedHandle C.uintptr_t
	h := uintptr(C.linzhuoSCKStartAudio(C.int(fd), &failedHandle, &cErr))
	if h == 0 {
		return nil, sckStartError(r, fd, uintptr(failedHandle), cErr, "ScreenCaptureKit 音频启动失败")
	}
	return &sckAudioStream{handle: h, reader: r}, nil
}

func (s *sckAudioStream) Close() {
	// The cancellation callback and the caller's deferred cleanup can race.
	// The reader stays valid for an in-flight Read until Close wakes it up.
	s.closeOnce.Do(func() {
		_ = s.reader.Close()
		C.linzhuoSCKStop(C.uintptr_t(s.handle))
	})
}

// streamSCKVideo captures GPU-scaled frames via macOS ScreenCaptureKit or
// CGDisplayStream and encodes them zero-copy in hardware VideoToolbox
// (VTCompressionSession), packetizing H.264 NAL units directly to RFC 6184 RTP
// without CPU copies or an FFmpeg video subprocess.
func streamSCKVideo(ctx context.Context, config Config, encoder encoderSettings, write func([]byte) error) (bool, error) {
	return streamNativeDarwinVideo(ctx, config, encoder, write, false)
}

func streamCGDSVideo(ctx context.Context, config Config, encoder encoderSettings, write func([]byte) error) (bool, error) {
	return streamNativeDarwinVideo(ctx, config, encoder, write, true)
}

func streamNativeDarwinVideo(ctx context.Context, config Config, encoder encoderSettings, write func([]byte) error, useCGDS bool) (bool, error) {
	label := "ScreenCaptureKit+VideoToolbox"
	if useCGDS {
		label = "CGDisplayStream+VideoToolbox"
		if !cgdsVideoSupported() {
			return false, errors.New("CGDisplayStream unavailable")
		}
	} else if !sckVideoSupported() {
		return false, errors.New("ScreenCaptureKit unavailable")
	}
	r, fd, err := openSCKPipe()
	if err != nil {
		return false, err
	}

	profileCode := 1 // main
	switch strings.ToLower(config.H264Profile) {
	case "baseline", "constrained_baseline":
		profileCode = 0
	case "high":
		profileCode = 2
	}

	displayIdx, _ := strconv.Atoi(config.Display)
	startAt := time.Now()
	var actualW, actualH C.int
	var cErr *C.char
	var failedHandle C.uintptr_t
	targetFPS := config.FrameRateUpdates.currentOr(config.FPS)
	captureFPS := max(targetFPS, config.FPS)
	if config.FrameRateUpdates != nil {
		captureFPS = max(captureFPS, config.FrameRateUpdates.maxFPS)
	}
	var handle uintptr
	if useCGDS {
		handle = uintptr(C.linzhuoCGDSStartVideo(
			C.int(displayIdx), C.int(config.Width), C.int(config.Height), C.int(targetFPS), C.int(captureFPS),
			C.int(config.BitrateKbps), C.int(profileCode),
			C.int(fd), &actualW, &actualH, &failedHandle, &cErr,
		))
	} else {
		handle = uintptr(C.linzhuoSCKStartVideo(
			C.int(displayIdx), C.int(config.Width), C.int(config.Height), C.int(targetFPS), C.int(captureFPS),
			C.int(config.BitrateKbps), C.int(profileCode),
			C.int(fd), &actualW, &actualH, &failedHandle, &cErr,
		))
	}
	if handle == 0 {
		return false, sckStartError(r, fd, uintptr(failedHandle), cErr, label+" 视频启动失败")
	}

	var cover *SCKCurtainTarget
	if !useCGDS {
		cover = &SCKCurtainTarget{ctx: ctx, handle: handle}
		curtainStreams.Lock()
		curtainStreams.live[cover] = true
		curtainStreams.Unlock()
	}

	stopFPSUpdates := config.FrameRateUpdates.bind(func(fps int) {
		C.linzhuoSCKSetVideoFPS(C.uintptr_t(handle), C.int(fps))
	})
	stopUpdates := config.BitrateUpdates.bind(ctx, func(kbps int) error {
		result := C.linzhuoSCKSetVideoBitrate(C.uintptr_t(handle), C.int(kbps))
		if result.active == 0 {
			return ErrLiveBitrateUnsupported
		}
		if result.average != 0 {
			return fmt.Errorf("VideoToolbox bitrate update rejected: AverageBitRate OSStatus=%d", result.average)
		}
		if result.limit != 0 {
			return fmt.Errorf("VideoToolbox bitrate update rejected: DataRateLimits OSStatus=%d, AverageBitRate rollback OSStatus=%d", result.limit, result.rollback)
		}
		return nil
	})
	kfStop := make(chan struct{})
	var kfWG sync.WaitGroup
	if config.KeyFrameRequests != nil {
		kfWG.Add(1)
		go func() {
			defer kfWG.Done()
			for {
				select {
				case <-kfStop:
					return
				case <-ctx.Done():
					return
				case <-config.KeyFrameRequests:
					C.linzhuoSCKRequestKeyFrame(C.uintptr_t(handle))
				}
			}
		}()
	}
	var stopOnce sync.Once
	stopNative := func() {
		stopOnce.Do(func() {
			close(kfStop)
			kfWG.Wait()
			// Release any pending native pipe write before joining the update
			// worker or stopping the sample queue it uses.
			_ = r.Close()
			stopFPSUpdates()
			stopUpdates()
			if cover != nil {
				curtainStreams.Lock()
				delete(curtainStreams.live, cover)
				curtainStreams.Unlock()
			}
			C.linzhuoSCKStop(C.uintptr_t(handle))
		})
	}
	defer stopNative()

	doneWatch := make(chan struct{})
	defer close(doneWatch)
	go func() {
		select {
		case <-ctx.Done():
			stopNative()
		case <-doneWatch:
		}
	}()

	slog.Info("starting "+label+" zero-copy capture",
		"encoder", encoder.name, "size", fmt.Sprintf("%dx%d", int(actualW), int(actualH)),
		"fps", config.FPS, "bitrateKbps", config.BitrateKbps, "profile", config.H264Profile)

	const nativeStartupTimeout = 3 * time.Second
	_ = r.SetReadDeadline(time.Now().Add(nativeStartupTimeout))

	br := bufio.NewReaderSize(r, 256*1024)
	packetizer := newH264RTPPacketizer()
	var hdr [16]byte
	var payloadBuf []byte
	var nals [][]byte
	started := false

	for {
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			if ctx.Err() != nil {
				return started, ctx.Err()
			}
			diag := C.linzhuoNativeCaptureDiag(C.uintptr_t(handle))
			return started, fmt.Errorf("%s (%s) [capFrames=%d vtErr=%d]: %w", label, encoder.name, uint64(diag.capFrames), int(diag.vtLastErr), err)
		}
		pts90k := binary.BigEndian.Uint32(hdr[0:4])
		flags := binary.BigEndian.Uint32(hdr[4:8])
		paramLen := int(binary.BigEndian.Uint32(hdr[8:12]))
		avccLen := int(binary.BigEndian.Uint32(hdr[12:16]))
		nalLenSize := int((flags >> 8) & 0xff)
		if nalLenSize < 1 || nalLenSize > 4 {
			nalLenSize = 4
		}
		need := paramLen + avccLen
		if paramLen < 0 || avccLen <= 0 || need > 16*1024*1024 {
			return started, fmt.Errorf("%s: invalid frame sizes param=%d avcc=%d", label, paramLen, avccLen)
		}
		if cap(payloadBuf) < need {
			payloadBuf = make([]byte, need)
		}
		buf := payloadBuf[:need]
		if _, err := io.ReadFull(br, buf); err != nil {
			if ctx.Err() != nil {
				return started, ctx.Err()
			}
			diag := C.linzhuoNativeCaptureDiag(C.uintptr_t(handle))
			return started, fmt.Errorf("%s (%s) payload [capFrames=%d vtErr=%d]: %w", label, encoder.name, uint64(diag.capFrames), int(diag.vtLastErr), err)
		}

		nals = nals[:0]
		if paramLen > 0 {
			nals = append(nals, parseParamSets(buf[:paramLen])...)
		}
		nals = append(nals, parseAVCCNALUs(buf[paramLen:], nalLenSize)...)
		if len(nals) == 0 {
			continue
		}

		if !started {
			started = true
			diag := C.linzhuoNativeCaptureDiag(C.uintptr_t(handle))
			slog.Info(label+" zero-copy capture started",
				"size", fmt.Sprintf("%dx%d", int(actualW), int(actualH)),
				"fps", config.FPS, "llrc", diag.llrc != 0, "firstFrameMs", time.Since(startAt).Milliseconds())
		}
		_ = r.SetReadDeadline(time.Now().Add(stallTimeout))

		if err := packetizer.Packetize(nals, pts90k, write); err != nil {
			return started, fmt.Errorf("deliver RTP packet: %w", err)
		}
	}
}
