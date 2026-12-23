package sim

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// WifiHandler stands in for the web interface of the machine's Wifi chip,
// as far as medewid reads it: GET /mqtt, in the shape seen on the machine
// (docs/machine-behaviour.md), with the given signal strength (dBm) and free
// memory (bytes). Everything else is refused.
func WifiHandler(rssi, heapFree int) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /mqtt", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"mqtt-enable":       0,
			"mqtt-password":     "",
			"mqtt-status-value": fmt.Sprintf(`{"rssi":%d, "heap_free":%d}`, rssi, heapFree),
		})
	})
	return mux
}
