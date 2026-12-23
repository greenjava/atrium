//go:build wasip1

// Command http-client is an example Atrium WASM plugin that calls allowlisted
// HTTP endpoints through the host-provided atrium.http_request import.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strings"
	"unsafe"
)

type input struct {
	Kind    string `json:"kind"`
	Action  string `json:"action"`
	Request struct {
		Method string            `json:"method"`
		Query  map[string]string `json:"query"`
	} `json:"request"`
}

type upstreamResponse struct {
	Status  int                 `json:"status"`
	Headers map[string][]string `json:"headers"`
	Body    string              `json:"body"`
}

const responseBufferSize = 1 << 20

//go:wasmimport atrium http_request
//go:noescape
func httpRequest(reqPtr uint32, reqLen uint32, respPtr uint32, respCap uint32) int32

func main() {
	if len(os.Args) < 3 || os.Args[1] != "action" || os.Args[2] != "fetch" {
		fail("unsupported invocation")
	}
	var in input
	if err := json.NewDecoder(os.Stdin).Decode(&in); err != nil {
		fail("invalid input: " + err.Error())
	}
	target := strings.TrimSpace(in.Request.Query["url"])
	if target == "" {
		fail("url query parameter is required")
	}
	method := strings.ToUpper(strings.TrimSpace(in.Request.Query["method"]))
	if method == "" {
		method = "GET"
	}
	request := map[string]any{
		"method":  method,
		"url":     target,
		"headers": map[string]string{"Accept": "application/json"},
	}
	if body := in.Request.Query["body"]; body != "" {
		request["body"] = body
	}
	requestPayload, err := json.Marshal(request)
	if err != nil {
		fail("encode request: " + err.Error())
	}
	responseBuffer := make([]byte, responseBufferSize)
	written := httpRequest(
		uint32(uintptr(unsafe.Pointer(&requestPayload[0]))), uint32(len(requestPayload)),
		uint32(uintptr(unsafe.Pointer(&responseBuffer[0]))), uint32(len(responseBuffer)),
	)
	runtime.KeepAlive(requestPayload)
	runtime.KeepAlive(responseBuffer)
	if written < 0 {
		fail(httpErrorMessage(written))
	}
	var upstream upstreamResponse
	if err := json.Unmarshal(responseBuffer[:written], &upstream); err != nil {
		fail("decode host response: " + err.Error())
	}
	output := map[string]any{
		"plugin":  "http-client",
		"url":     target,
		"status":  upstream.Status,
		"headers": upstream.Headers,
		"body":    upstream.Body,
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(output); err != nil {
		fail("encode output: " + err.Error())
	}
}

func httpErrorMessage(code int32) string {
	switch code {
	case -1:
		return "invalid host bridge arguments"
	case -2:
		return "invalid HTTP request"
	case -3:
		return "request denied by HTTP allowlist or address policy"
	case -4:
		return "upstream request failed"
	case -5:
		return "response too large"
	default:
		return fmt.Sprintf("host HTTP error %d", code)
	}
}

func fail(message string) {
	fmt.Fprintln(os.Stderr, message)
	os.Exit(1)
}
