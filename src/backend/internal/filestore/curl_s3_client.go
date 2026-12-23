package filestore

/*
#cgo pkg-config: libcurl
#include <curl/curl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static size_t nelvi_write_file(void *ptr, size_t size, size_t nmemb, void *userdata) {
    return fwrite(ptr, size, nmemb, (FILE*)userdata);
}
static size_t nelvi_read_file(void *ptr, size_t size, size_t nmemb, void *userdata) {
    return fread(ptr, size, nmemb, (FILE*)userdata);
}

static int nelvi_curl_global_init() {
    return (int)curl_global_init(CURL_GLOBAL_DEFAULT);
}

static int nelvi_curl_request(
    const char *method,
    const char *url,
    const char *userpwd,
    const char *sigv4,
    const char *headers_blob,
    const char *range_value,
    const char *upload_path,
    long long upload_offset,
    long long upload_size,
    const char *body_path,
    long long body_size,
    const char *response_path,
    const char *header_path,
    int insecure,
    long *status,
    char *errbuf,
    size_t errbuf_len
) {
    CURL *curl = curl_easy_init();
    if (!curl) {
        snprintf(errbuf, errbuf_len, "curl_easy_init failed");
        return (int)CURLE_FAILED_INIT;
    }
    FILE *out = fopen(response_path, "wb");
    FILE *hout = fopen(header_path, "wb");
    FILE *upload = NULL;
    FILE *body = NULL;
    struct curl_slist *headers = NULL;
    char *headers_copy = NULL;
    int rc = (int)CURLE_OK;

    if (!out || !hout) {
        snprintf(errbuf, errbuf_len, "unable to open curl output files");
        rc = (int)CURLE_WRITE_ERROR;
        goto cleanup;
    }

    curl_easy_setopt(curl, CURLOPT_URL, url);
    curl_easy_setopt(curl, CURLOPT_USERPWD, userpwd);
    curl_easy_setopt(curl, CURLOPT_AWS_SIGV4, sigv4);
    curl_easy_setopt(curl, CURLOPT_NOSIGNAL, 1L);
    curl_easy_setopt(curl, CURLOPT_CONNECTTIMEOUT, 10L);
    curl_easy_setopt(curl, CURLOPT_TIMEOUT, 300L);
    curl_easy_setopt(curl, CURLOPT_FOLLOWLOCATION, 0L);
    curl_easy_setopt(curl, CURLOPT_WRITEFUNCTION, nelvi_write_file);
    curl_easy_setopt(curl, CURLOPT_WRITEDATA, out);
    curl_easy_setopt(curl, CURLOPT_HEADERFUNCTION, nelvi_write_file);
    curl_easy_setopt(curl, CURLOPT_HEADERDATA, hout);
    curl_easy_setopt(curl, CURLOPT_ERRORBUFFER, errbuf);
    if (insecure) {
        curl_easy_setopt(curl, CURLOPT_SSL_VERIFYPEER, 0L);
        curl_easy_setopt(curl, CURLOPT_SSL_VERIFYHOST, 0L);
    }

    if (headers_blob && headers_blob[0]) {
        headers_copy = strdup(headers_blob);
        if (!headers_copy) {
            snprintf(errbuf, errbuf_len, "header allocation failed");
            rc = (int)CURLE_OUT_OF_MEMORY;
            goto cleanup;
        }
        char *saveptr = NULL;
        char *line = strtok_r(headers_copy, "\n", &saveptr);
        while (line) {
            if (line[0]) headers = curl_slist_append(headers, line);
            line = strtok_r(NULL, "\n", &saveptr);
        }
        curl_easy_setopt(curl, CURLOPT_HTTPHEADER, headers);
    }
    if (range_value && range_value[0]) curl_easy_setopt(curl, CURLOPT_RANGE, range_value);

    if (strcmp(method, "HEAD") == 0) {
        curl_easy_setopt(curl, CURLOPT_NOBODY, 1L);
    } else if (strcmp(method, "GET") == 0) {
        curl_easy_setopt(curl, CURLOPT_HTTPGET, 1L);
    } else if (strcmp(method, "DELETE") == 0) {
        curl_easy_setopt(curl, CURLOPT_CUSTOMREQUEST, "DELETE");
    } else if (strcmp(method, "PUT") == 0) {
        upload = fopen(upload_path, "rb");
        if (!upload) {
            snprintf(errbuf, errbuf_len, "unable to open upload file");
            rc = (int)CURLE_READ_ERROR;
            goto cleanup;
        }
        if (upload_offset > 0 && fseeko(upload, (off_t)upload_offset, SEEK_SET) != 0) {
            snprintf(errbuf, errbuf_len, "unable to seek upload file");
            rc = (int)CURLE_READ_ERROR;
            goto cleanup;
        }
        curl_easy_setopt(curl, CURLOPT_UPLOAD, 1L);
        curl_easy_setopt(curl, CURLOPT_READFUNCTION, nelvi_read_file);
        curl_easy_setopt(curl, CURLOPT_READDATA, upload);
        curl_easy_setopt(curl, CURLOPT_INFILESIZE_LARGE, (curl_off_t)upload_size);
    } else if (strcmp(method, "POST") == 0) {
        curl_easy_setopt(curl, CURLOPT_POST, 1L);
        if (body_path && body_path[0]) {
            body = fopen(body_path, "rb");
            if (!body) {
                snprintf(errbuf, errbuf_len, "unable to open request body file");
                rc = (int)CURLE_READ_ERROR;
                goto cleanup;
            }
            curl_easy_setopt(curl, CURLOPT_READFUNCTION, nelvi_read_file);
            curl_easy_setopt(curl, CURLOPT_READDATA, body);
            curl_easy_setopt(curl, CURLOPT_POSTFIELDSIZE_LARGE, (curl_off_t)body_size);
        } else {
            curl_easy_setopt(curl, CURLOPT_POSTFIELDSIZE, 0L);
        }
    } else {
        curl_easy_setopt(curl, CURLOPT_CUSTOMREQUEST, method);
    }

    {
        CURLcode code = curl_easy_perform(curl);
        rc = (int)code;
        if (code == CURLE_OK) curl_easy_getinfo(curl, CURLINFO_RESPONSE_CODE, status);
    }

cleanup:
    if (upload) fclose(upload);
    if (body) fclose(body);
    if (out) fclose(out);
    if (hout) fclose(hout);
    if (headers) curl_slist_free_all(headers);
    if (headers_copy) free(headers_copy);
    curl_easy_cleanup(curl);
    return rc;
}
*/
import "C"

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"unsafe"
)

const emptySHA256Hex = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

type curlS3Client struct {
	accessKey    string
	secretKey    string
	region       string
	sessionToken string
	insecure     bool
	tempDir      string
}

type curlResult struct {
	Status  int
	Headers map[string]string
	Body    []byte
}

var curlInit struct {
	once sync.Once
	err  error
}

func newCurlS3Client(accessKey, secretKey, region, sessionToken, tempDir string, insecure bool) (*curlS3Client, error) {
	curlInit.once.Do(func() {
		if code := int(C.nelvi_curl_global_init()); code != 0 {
			curlInit.err = fmt.Errorf("libcurl global init failed: %d", code)
		}
	})
	if curlInit.err != nil {
		return nil, curlInit.err
	}
	if strings.TrimSpace(accessKey) == "" || strings.TrimSpace(secretKey) == "" {
		return nil, errors.New("S3 access key and secret key are required")
	}
	if err := os.MkdirAll(tempDir, 0700); err != nil {
		return nil, err
	}
	return &curlS3Client{accessKey: accessKey, secretKey: secretKey, region: region, sessionToken: sessionToken, insecure: insecure, tempDir: tempDir}, nil
}

func (c *curlS3Client) request(method, rawURL string, headers map[string]string, rangeValue, uploadPath string, uploadOffset, uploadSize int64, body []byte) (curlResult, error) {
	response, err := os.CreateTemp(c.tempDir, "s3-response-*")
	if err != nil {
		return curlResult{}, err
	}
	responsePath := response.Name()
	_ = response.Close()
	defer os.Remove(responsePath)
	headerFile, err := os.CreateTemp(c.tempDir, "s3-headers-*")
	if err != nil {
		return curlResult{}, err
	}
	headerPath := headerFile.Name()
	_ = headerFile.Close()
	defer os.Remove(headerPath)
	bodyPath := ""
	if body != nil {
		f, err := os.CreateTemp(c.tempDir, "s3-body-*")
		if err != nil {
			return curlResult{}, err
		}
		bodyPath = f.Name()
		if _, err := f.Write(body); err != nil {
			f.Close()
			os.Remove(bodyPath)
			return curlResult{}, err
		}
		if err := f.Close(); err != nil {
			os.Remove(bodyPath)
			return curlResult{}, err
		}
		defer os.Remove(bodyPath)
	}

	allHeaders := make([]string, 0, len(headers)+2)
	hasPayloadHash := false
	for k, v := range headers {
		if strings.EqualFold(strings.TrimSpace(k), "x-amz-content-sha256") {
			hasPayloadHash = true
		}
		allHeaders = append(allHeaders, k+": "+v)
	}
	if !hasPayloadHash {
		// S3 SigV4 requires x-amz-content-sha256. Newer libcurl versions add
		// it for aws:s3 automatically, but Debian bookworm's libcurl does not
		// reliably do so for custom S3 endpoints. Explicitly providing the
		// value keeps Nelvi compatible with AWS S3, RustFS and other strict
		// S3 implementations independent of the runtime libcurl version.
		payloadHash := emptySHA256Hex
		if uploadPath != "" {
			payloadHash = "UNSIGNED-PAYLOAD"
		} else if body != nil {
			sum := sha256.Sum256(body)
			payloadHash = hex.EncodeToString(sum[:])
		}
		allHeaders = append(allHeaders, "x-amz-content-sha256: "+payloadHash)
	}
	if strings.TrimSpace(c.sessionToken) != "" {
		allHeaders = append(allHeaders, "x-amz-security-token: "+c.sessionToken)
	}
	headerBlob := strings.Join(allHeaders, "\n")
	userpwd := c.accessKey + ":" + c.secretKey
	sigv4 := "aws:amz:" + c.region + ":s3"

	cmethod := C.CString(method)
	defer C.free(unsafe.Pointer(cmethod))
	curlURL := C.CString(rawURL)
	defer C.free(unsafe.Pointer(curlURL))
	cuserpwd := C.CString(userpwd)
	defer C.free(unsafe.Pointer(cuserpwd))
	csigv4 := C.CString(sigv4)
	defer C.free(unsafe.Pointer(csigv4))
	cheaders := C.CString(headerBlob)
	defer C.free(unsafe.Pointer(cheaders))
	crange := C.CString(rangeValue)
	defer C.free(unsafe.Pointer(crange))
	cupload := C.CString(uploadPath)
	defer C.free(unsafe.Pointer(cupload))
	cbody := C.CString(bodyPath)
	defer C.free(unsafe.Pointer(cbody))
	cresponse := C.CString(responsePath)
	defer C.free(unsafe.Pointer(cresponse))
	cheaderPath := C.CString(headerPath)
	defer C.free(unsafe.Pointer(cheaderPath))
	errbuf := make([]byte, 512)
	var status C.long
	code := int(C.nelvi_curl_request(cmethod, curlURL, cuserpwd, csigv4, cheaders, crange, cupload, C.longlong(uploadOffset), C.longlong(uploadSize), cbody, C.longlong(len(body)), cresponse, cheaderPath, boolInt(c.insecure), &status, (*C.char)(unsafe.Pointer(&errbuf[0])), C.size_t(len(errbuf))))
	if code != 0 {
		msg := strings.TrimSpace(string(errbuf[:bytesUntilZero(errbuf)]))
		if msg == "" {
			msg = "libcurl error " + strconv.Itoa(code)
		}
		return curlResult{}, errors.New(msg)
	}
	rawBody, err := os.ReadFile(responsePath)
	if err != nil {
		return curlResult{}, err
	}
	parsedHeaders, err := parseCurlHeaders(headerPath)
	if err != nil {
		return curlResult{}, err
	}
	return curlResult{Status: int(status), Headers: parsedHeaders, Body: rawBody}, nil
}

func parseCurlHeaders(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]string{}
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(strings.ToUpper(line), "HTTP/") {
			continue
		}
		if i := strings.IndexByte(line, ':'); i > 0 {
			out[strings.ToLower(strings.TrimSpace(line[:i]))] = strings.TrimSpace(line[i+1:])
		}
	}
	return out, s.Err()
}
func boolInt(v bool) C.int {
	if v {
		return 1
	}
	return 0
}
func bytesUntilZero(v []byte) int {
	for i, b := range v {
		if b == 0 {
			return i
		}
	}
	return len(v)
}
