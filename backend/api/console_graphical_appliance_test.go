package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"image/png"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestInstalledGraphicalConsole(t *testing.T) {
	base := os.Getenv("BBHYPER_CI_GRAPHICAL_CONSOLE_VM")
	if base == "" {
		t.Skip("requires the installed BBHyper appliance and graphical probe guest")
	}
	dial, origin, support, readOnly := applianceConsole(t)
	graphical := base + "/graphical-console"
	if denied, status, err := dial(graphical, origin, readOnly); err == nil || status != http.StatusForbidden {
		if denied != nil {
			_ = denied.CloseNow()
		}
		t.Fatalf("graphical console for read-only role returned %d: %v", status, err)
	}
	open := func(endpoint string) *websocket.Conn {
		t.Helper()
		ws, status, err := dial(endpoint, origin, support)
		if err != nil {
			t.Fatalf("console handshake returned %d: %v", status, err)
		}
		t.Cleanup(func() { _ = ws.CloseNow() })
		return ws
	}
	serial := open(base + "/serial-console")
	// Give nested KVM time to boot without extending the console I/O deadline.
	boot, finishBoot := context.WithTimeout(t.Context(), 4*time.Minute)
	defer finishBoot()
	kind, data, err := serial.Read(boot)
	if err != nil || kind != websocket.MessageText || string(data) != "ready" {
		t.Fatalf("could not attach the guest's serial witness: %v", err)
	}
	readConsoleMarker(t, boot, serial, "BBHYPER_GRAPHICAL_VM_READY")
	finishBoot()
	t.Log("Guest boot and serial input-device readiness confirmed")

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ws := open(graphical)
	stream := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	defer stream.Close()
	vmID := base[strings.LastIndex(base, "/")+1:]
	width, height := initializeGraphicalProbe(t, stream, vmID)
	t.Logf("Graphical socket negotiated RFB at %dx%d", width, height)
	checkGraphicalFramebuffer(t, stream, width, height)
	t.Log("Graphical console returned a visible framebuffer")
	previewURL := "https" + strings.TrimPrefix(base, "wss") + "/console-preview"
	httpClient := applianceHTTPClient(t, os.Getenv("BBHYPER_CI_CONSOLE_CERT"))
	for _, trial := range []struct {
		cookie string
		status int
	}{{readOnly, http.StatusForbidden}, {support, http.StatusOK}} {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, previewURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Cookie", trial.cookie)
		response, err := httpClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != trial.status || response.Header.Get("Cache-Control") != "private, no-store" {
			response.Body.Close()
			t.Fatalf("preview returned %d, want %d with no-store", response.StatusCode, trial.status)
		}
		if trial.status == http.StatusOK {
			frame, err := png.DecodeConfig(response.Body)
			if err != nil || frame.Width != int(width) || frame.Height != int(height) {
				response.Body.Close()
				t.Fatalf("unexpected console preview geometry: %+v, %v", frame, err)
			}
		}
		response.Body.Close()
	}
	t.Log("The private preview was authorized and served while the interactive session stayed open.")

	sendGraphicalInput(t, stream, []byte{4, 1, 0, 0, 0, 0, 0, 'a', 4, 0, 0, 0, 0, 0, 0, 'a'})
	readConsoleMarker(t, ctx, serial, "BBHYPER_GRAPHICAL_KEY_OK")
	t.Log("Guest received the graphical keyboard event")
	pointer := []byte{5, 1, 0, 0, 0, 0, 5, 0, 0, 0, 0, 0}
	for _, start := range []int{0, 6} {
		binary.BigEndian.PutUint16(pointer[start+2:], width/2)
		binary.BigEndian.PutUint16(pointer[start+4:], height/2)
	}
	sendGraphicalInput(t, stream, pointer)
	readConsoleMarker(t, ctx, serial, "BBHYPER_GRAPHICAL_MOUSE_OK")
	t.Log("Guest received the graphical pointer event")
}

func initializeGraphicalProbe(t *testing.T, stream io.ReadWriter, vmID string) (width, height uint16) {
	t.Helper()
	if version := string(readGraphicalReply(t, stream, 12)); version != "RFB 003.008\n" {
		t.Fatalf("unexpected QEMU RFB version %q", version)
	}
	sendGraphicalInput(t, stream, []byte("RFB 003.008\n"))
	count := int(readGraphicalReply(t, stream, 1)[0])
	if count == 0 || !bytes.Contains(readGraphicalReply(t, stream, count), []byte{1}) {
		t.Fatal("QEMU did not offer the private socket security type")
	}
	sendGraphicalInput(t, stream, []byte{1})
	if binary.BigEndian.Uint32(readGraphicalReply(t, stream, 4)) != 0 {
		t.Fatal("QEMU rejected the private console socket")
	}
	sendGraphicalInput(t, stream, []byte{1})
	screen := readGraphicalReply(t, stream, 24)
	width, height = binary.BigEndian.Uint16(screen), binary.BigEndian.Uint16(screen[2:])
	nameLength := binary.BigEndian.Uint32(screen[20:])
	if width == 0 || height == 0 || width > 4096 || height > 4096 || screen[4] != 32 || nameLength > 4096 {
		t.Fatalf("invalid guest framebuffer: %dx%d, %d bpp", width, height, screen[4])
	}
	if name := string(readGraphicalReply(t, stream, int(nameLength))); !strings.Contains(name, vmID) {
		t.Fatalf("unexpected QEMU console name %q", name)
	}
	return width, height
}

func checkGraphicalFramebuffer(t *testing.T, stream io.ReadWriter, width, height uint16) {
	t.Helper()
	// Choose raw encoding so the fixture can inspect sampled pixels without a decoder.
	sendGraphicalInput(t, stream, []byte{2, 0, 0, 1, 0, 0, 0, 0})
	request := []byte{3, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint16(request[6:], width)
	binary.BigEndian.PutUint16(request[8:], height)
	sendGraphicalInput(t, stream, request)
	update := readGraphicalReply(t, stream, 4)
	rectangles := binary.BigEndian.Uint16(update[2:])
	if update[0] != 0 || rectangles == 0 || rectangles > 2048 {
		t.Fatalf("the guest did not return a framebuffer update: %v", update)
	}
	firstPixelFound := false
	hasVisibleContent := false
	var firstPixel uint32
	for range rectangles {
		rect := readGraphicalReply(t, stream, 12)
		w, h := binary.BigEndian.Uint16(rect[4:]), binary.BigEndian.Uint16(rect[6:])
		if w == 0 || h == 0 || w > width || h > height || binary.BigEndian.Uint32(rect[8:]) != 0 {
			t.Fatalf("invalid raw rectangle: %v", rect)
		}
		for range h {
			pixels := readGraphicalReply(t, stream, 4*int(w))
			for i := 0; i < len(pixels); i += 4 {
				pixel := binary.LittleEndian.Uint32(pixels[i:])
				if firstPixelFound && pixel != firstPixel {
					hasVisibleContent = true
				}
				if !firstPixelFound {
					firstPixel, firstPixelFound = pixel, true
				}
			}
		}
	}
	if !hasVisibleContent {
		t.Fatal("the graphical console returned a uniform framebuffer")
	}
}

func sendGraphicalInput(t *testing.T, stream io.Writer, data []byte) {
	t.Helper()
	if _, err := stream.Write(data); err != nil {
		t.Fatal(err)
	}
}

func readGraphicalReply(t *testing.T, stream io.Reader, n int) []byte {
	t.Helper()
	data := make([]byte, n)
	if _, err := io.ReadFull(stream, data); err != nil {
		t.Fatal(err)
	}
	return data
}
