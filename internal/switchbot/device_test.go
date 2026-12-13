package switchbot

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const testDevice = "device-001"

func newTestClient(serverURL string) *Client {
	return NewClient(testToken, testSecret,
		WithBaseURL(serverURL),
		WithClock(fixedClock(time.UnixMilli(1700000000000))),
		WithNonce(fixedNonce("nonce-value")),
	)
}

func TestTemperature_ReturnsTemperatureFromDeviceStatus(t *testing.T) {
	t.Parallel()

	// Arrange
	var gotMethod, gotPath, gotSign string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotSign = r.Method, r.URL.Path, r.Header.Get("sign")
		_, _ = w.Write([]byte(`{"statusCode":100,"body":{"deviceId":"device-001","deviceType":"Hub 3","temperature":27.4,"humidity":45},"message":"success"}`))
	}))
	defer server.Close()

	// Act
	got, err := newTestClient(server.URL).Temperature(context.Background(), testDevice)

	// Assert
	if err != nil {
		t.Fatalf("Temperature() error = %v", err)
	}
	if got != 27.4 {
		t.Errorf("Temperature() = %v, want 27.4", got)
	}
	if gotMethod != http.MethodGet || gotPath != "/v1.1/devices/device-001/status" {
		t.Errorf("request = %s %s, want GET /v1.1/devices/device-001/status", gotMethod, gotPath)
	}
	if want := sign(testToken, testSecret, "1700000000000", "nonce-value"); gotSign != want {
		t.Errorf("sign header = %q, want %q", gotSign, want)
	}
}

func TestTemperature_Errors(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		httpStatus int
		body       string
	}{
		"no temperature in body": {http.StatusOK, `{"statusCode":100,"body":{"deviceType":"Curtain"},"message":"success"}`},
		"statusCode error":       {http.StatusOK, `{"statusCode":190,"body":{},"message":"device not found"}`},
		"http error":             {http.StatusInternalServerError, `{}`},
		"body is not an object":  {http.StatusOK, `{"statusCode":100,"body":"oops","message":"success"}`},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Arrange
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.httpStatus)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			// Act
			_, err := newTestClient(server.URL).Temperature(context.Background(), testDevice)

			// Assert
			if err == nil {
				t.Fatal("Temperature() error = nil, want error")
			}
		})
	}
}

func TestTemperature_EmptyDeviceID(t *testing.T) {
	t.Parallel()

	if _, err := NewClient(testToken, testSecret).Temperature(context.Background(), ""); err == nil {
		t.Fatal("Temperature(\"\") error = nil, want error")
	}
}

func TestTurnOnAirConditioner_SendsSetAllCommand(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		mode          AirConditionerMode
		temperature   int
		wantParameter string
	}{
		"cool": {AirConditionerModeCool, 25, "25,2,1,on"},
		"heat": {AirConditionerModeHeat, 22, "22,5,1,on"},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Arrange
			var gotMethod, gotPath, gotContentType string
			var gotBody commandRequest
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod, gotPath, gotContentType = r.Method, r.URL.Path, r.Header.Get("Content-Type")
				raw, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(raw, &gotBody)
				_, _ = w.Write([]byte(`{"statusCode":100,"body":{},"message":"success"}`))
			}))
			defer server.Close()

			// Act
			err := newTestClient(server.URL).TurnOnAirConditioner(context.Background(), testDevice, tc.mode, tc.temperature)

			// Assert
			if err != nil {
				t.Fatalf("TurnOnAirConditioner() error = %v", err)
			}
			if gotMethod != http.MethodPost || gotPath != "/v1.1/devices/device-001/commands" {
				t.Errorf("request = %s %s, want POST /v1.1/devices/device-001/commands", gotMethod, gotPath)
			}
			if gotContentType != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", gotContentType)
			}
			want := commandRequest{CommandType: "command", Command: "setAll", Parameter: tc.wantParameter}
			if gotBody != want {
				t.Errorf("body = %+v, want %+v", gotBody, want)
			}
		})
	}
}

func TestTurnOnAirConditioner_StatusCodeError(t *testing.T) {
	t.Parallel()

	// Arrange
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"statusCode":160,"body":{},"message":"command is not supported"}`))
	}))
	defer server.Close()

	// Act
	err := newTestClient(server.URL).TurnOnAirConditioner(context.Background(), testDevice, AirConditionerModeCool, 25)

	// Assert
	if err == nil {
		t.Fatal("TurnOnAirConditioner() error = nil, want error")
	}
}

func TestTurnOnAirConditioner_EmptyDeviceID(t *testing.T) {
	t.Parallel()

	if err := NewClient(testToken, testSecret).TurnOnAirConditioner(context.Background(), "", AirConditionerModeCool, 25); err == nil {
		t.Fatal("TurnOnAirConditioner(\"\") error = nil, want error")
	}
}
