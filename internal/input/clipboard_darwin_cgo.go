//go:build darwin && cgo

package input

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework Foundation

#import <AppKit/AppKit.h>
#import <Foundation/Foundation.h>
#include <stdlib.h>
#include <string.h>

static long linzhuoPasteboardChangeCount(void) {
    @autoreleasepool {
        return (long)[[NSPasteboard generalPasteboard] changeCount];
    }
}

static int linzhuoPasteboardHasFiles(void) {
    @autoreleasepool {
        NSPasteboard *pb = [NSPasteboard generalPasteboard];
        return [pb availableTypeFromArray:@[NSPasteboardTypeFileURL]] != nil ? 1 : 0;
    }
}

static int linzhuoPasteboardHasImage(void) {
    @autoreleasepool {
        NSPasteboard *pb = [NSPasteboard generalPasteboard];
        if ([pb availableTypeFromArray:@[NSPasteboardTypeString]] != nil) {
            return 0;
        }
        return [pb availableTypeFromArray:@[NSPasteboardTypePNG, NSPasteboardTypeTIFF]] != nil ? 1 : 0;
    }
}

static int linzhuoPasteboardReadImagePNG(void **outBuf, size_t *outLen) {
    @autoreleasepool {
        *outBuf = NULL;
        *outLen = 0;
        NSPasteboard *pb = [NSPasteboard generalPasteboard];
        NSData *pngData = [pb dataForType:NSPasteboardTypePNG];
        if (!pngData || [pngData length] == 0) {
            NSData *tiffData = [pb dataForType:NSPasteboardTypeTIFF];
            if (tiffData && [tiffData length] > 0) {
                NSBitmapImageRep *rep = [NSBitmapImageRep imageRepWithData:tiffData];
                if (rep) {
                    pngData = [rep representationUsingType:NSBitmapImageFileTypePNG properties:@{}];
                }
            }
        }
        if (!pngData || [pngData length] == 0) {
            return 0;
        }
        size_t n = [pngData length];
        void *copy = malloc(n);
        if (!copy) {
            return -1;
        }
        memcpy(copy, [pngData bytes], n);
        *outBuf = copy;
        *outLen = n;
        return 1;
    }
}

static int linzhuoPasteboardWriteImagePNG(const void *data, size_t len) {
    @autoreleasepool {
        if (!data || len == 0) {
            return 0;
        }
        NSData *nsData = [NSData dataWithBytes:data length:len];
        if (!nsData) {
            return 0;
        }
        NSPasteboard *pb = [NSPasteboard generalPasteboard];
        [pb clearContents];
        return [pb setData:nsData forType:NSPasteboardTypePNG] ? 1 : 0;
    }
}

static char* linzhuoPasteboardReadText(int *hasText) {
    @autoreleasepool {
        *hasText = 0;
        NSPasteboard *pb = [NSPasteboard generalPasteboard];
        NSString *str = [pb stringForType:NSPasteboardTypeString];
        if (!str) {
            return NULL;
        }
        *hasText = 1;
        const char *utf8 = [str UTF8String];
        if (!utf8) {
            return strdup("");
        }
        return strdup(utf8);
    }
}

static int linzhuoPasteboardWriteText(const char *text, size_t len) {
    @autoreleasepool {
        NSString *str = [[NSString alloc] initWithBytes:text length:len encoding:NSUTF8StringEncoding];
        if (!str) {
            return 0;
        }
        NSPasteboard *pb = [NSPasteboard generalPasteboard];
        [pb clearContents];
        return [pb setString:str forType:NSPasteboardTypeString] ? 1 : 0;
    }
}

// Returns NUL-delimited file paths in outBuf (caller frees) and byte length in outLen.
static int linzhuoPasteboardReadFiles(char **outBuf, size_t *outLen) {
    @autoreleasepool {
        *outBuf = NULL;
        *outLen = 0;
        NSPasteboard *pb = [NSPasteboard generalPasteboard];
        NSDictionary *opts = @{ NSPasteboardURLReadingFileURLsOnlyKey: @YES };
        NSArray *urls = [pb readObjectsForClasses:@[[NSURL class]] options:opts];
        if (!urls || [urls count] == 0) {
            return 0;
        }
        NSMutableData *buf = [NSMutableData data];
        for (id obj in urls) {
            if (![obj isKindOfClass:[NSURL class]]) {
                continue;
            }
            NSURL *url = (NSURL *)obj;
            if (![url isFileURL]) {
                continue;
            }
            NSString *path = [url path];
            if (!path || [path length] == 0) {
                continue;
            }
            const char *utf8 = [path UTF8String];
            if (!utf8) {
                continue;
            }
            [buf appendBytes:utf8 length:strlen(utf8) + 1];
        }
        if ([buf length] == 0) {
            return 0;
        }
        char *copy = (char *)malloc([buf length]);
        if (!copy) {
            return -1;
        }
        memcpy(copy, [buf bytes], [buf length]);
        *outBuf = copy;
        *outLen = [buf length];
        return 1;
    }
}

// Writes NUL-delimited file paths into NSPasteboard as NSURL file objects.
static int linzhuoPasteboardWriteFiles(const char *nulPaths, size_t len) {
    @autoreleasepool {
        NSMutableArray<NSURL *> *urls = [NSMutableArray array];
        size_t pos = 0;
        while (pos < len) {
            size_t partLen = strnlen(nulPaths + pos, len - pos);
            if (partLen > 0) {
                NSString *path = [[NSString alloc] initWithBytes:(nulPaths + pos) length:partLen encoding:NSUTF8StringEncoding];
                if (path) {
                    NSURL *url = [NSURL fileURLWithPath:path];
                    if (url) {
                        [urls addObject:url];
                    }
                }
            }
            pos += partLen + 1;
        }
        if ([urls count] == 0) {
            return 0;
        }
        NSPasteboard *pb = [NSPasteboard generalPasteboard];
        [pb clearContents];
        return [pb writeObjects:urls] ? 1 : 0;
    }
}
*/
import "C"

import (
	"bytes"
	"context"
	"errors"
	"unsafe"
)

func macPasteboardChangeCount() int64 {
	return int64(C.linzhuoPasteboardChangeCount())
}

func macPasteboardHasFiles() bool {
	return C.linzhuoPasteboardHasFiles() != 0
}

func macPasteboardHasImage() bool {
	return C.linzhuoPasteboardHasImage() != 0
}

func macPasteboardReadImagePNG(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var outBuf unsafe.Pointer
	var outLen C.size_t
	rc := C.linzhuoPasteboardReadImagePNG(&outBuf, &outLen)
	if outBuf != nil {
		defer C.free(outBuf)
	}
	if rc < 0 {
		return nil, errors.New("读取 macOS 剪贴板图片失败")
	}
	if rc == 0 || outLen == 0 || outBuf == nil {
		return nil, nil
	}
	if outLen > C.size_t(MaxClipboardImageBytes) {
		return nil, errClipboardImageTooBig
	}
	raw := make([]byte, int(outLen))
	copy(raw, unsafe.Slice((*byte)(outBuf), int(outLen)))
	if err := ValidateClipboardPNG(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func macPasteboardWriteImagePNG(ctx context.Context, pngBytes []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ValidateClipboardPNG(pngBytes); err != nil {
		return err
	}
	cptr := C.CBytes(pngBytes)
	defer C.free(cptr)
	if C.linzhuoPasteboardWriteImagePNG(cptr, C.size_t(len(pngBytes))) == 0 {
		return errors.New("无法将图片写入 macOS 剪贴板")
	}
	return nil
}

func macPasteboardReadText(ctx context.Context) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	var hasText C.int
	ptr := C.linzhuoPasteboardReadText(&hasText)
	if ptr != nil {
		defer C.free(unsafe.Pointer(ptr))
	}
	if hasText == 0 {
		return "", false, nil
	}
	if ptr == nil {
		return "", true, nil
	}
	return C.GoString(ptr), true, nil
}

func macPasteboardWriteText(ctx context.Context, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var cptr *C.char
	if len(text) > 0 {
		cptr = C.CString(text)
		defer C.free(unsafe.Pointer(cptr))
	} else {
		empty := C.CString("")
		defer C.free(unsafe.Pointer(empty))
		cptr = empty
	}
	if C.linzhuoPasteboardWriteText(cptr, C.size_t(len(text))) == 0 {
		return errors.New("无法写入 macOS 剪贴板")
	}
	return nil
}

func macPasteboardReadFiles(ctx context.Context) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var outBuf *C.char
	var outLen C.size_t
	rc := C.linzhuoPasteboardReadFiles(&outBuf, &outLen)
	if outBuf != nil {
		defer C.free(unsafe.Pointer(outBuf))
	}
	if rc < 0 {
		return nil, errors.New("读取 macOS 剪贴板文件失败")
	}
	if rc == 0 || outLen == 0 || outBuf == nil {
		return nil, nil
	}
	length := int(outLen)
	if length < 0 || C.size_t(length) != outLen {
		return nil, errors.New("macOS 剪贴板文件列表过大")
	}
	raw := unsafe.Slice((*byte)(unsafe.Pointer(outBuf)), length)
	var paths []string
	for len(raw) > 0 {
		path, rest, _ := bytes.Cut(raw, []byte{0})
		if len(path) > 0 {
			paths = append(paths, string(path))
		}
		raw = rest
	}
	return paths, nil
}

func macPasteboardWriteFiles(ctx context.Context, paths []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var buf bytes.Buffer
	for _, p := range paths {
		buf.WriteString(p)
		buf.WriteByte(0)
	}
	raw := buf.Bytes()
	if len(raw) == 0 {
		return errors.New("没有可写入剪贴板的文件")
	}
	cptr := C.CBytes(raw)
	defer C.free(cptr)
	if C.linzhuoPasteboardWriteFiles((*C.char)(cptr), C.size_t(len(raw))) == 0 {
		return errors.New("无法将文件写入 macOS 剪贴板")
	}
	return nil
}
