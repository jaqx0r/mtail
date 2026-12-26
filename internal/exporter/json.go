// Copyright 2015 Google Inc. All Rights Reserved.
// This file is available under the Apache license.

package exporter

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/jaqx0r/mtail/internal/telemetry"
)

var exportJSONErrors = telemetry.NewCounter("exporter_json_errors", "Total number of JSON export marshalling errors.")

// HandleJSON exports the metrics in JSON format via HTTP.
func (e *Exporter) HandleJSON(w http.ResponseWriter, _ *http.Request) {
	b, err := json.MarshalIndent(e.store, "", "  ")
	if err != nil {
		exportJSONErrors.Add(1)
		slog.Info("error marshalling metrics into json", "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("content-type", "application/json")
	if _, err := w.Write(b); err != nil {
		slog.Error("error writing json response", "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}
