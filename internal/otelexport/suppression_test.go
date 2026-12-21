package otelexport

import (
	"strings"
	"testing"
)

func TestSuppressedFieldsIncludeGroupedAndRepeatedNames(t *testing.T) {
	suppressed := []string{
		"Auth", "Auth[2]", "X-Auth", "Vendor.Auth", "Auth.username", "Proxy-Authorization[3]", "Cookie.a",
		"api.key", "apikey", "X_API_KEY", "Password", "passwd", "SessionSecret", "credential", "Bearer", "Vendor.Token[2]",
	}
	kept := []string{"Author", "Authority", "OAuthor", "LocalMetrics.MOSLQ", "SIP.Call-ID", "X-Vendor[2]"}
	fields := make(map[string]string)
	for _, key := range append(append([]string{}, suppressed...), kept...) {
		fields[key] = "value-of-" + key
	}
	exporter := &Exporter{senderName: func(string) string { return "unknown" }}
	values := make(map[string]bool)
	for _, attr := range exporter.logAttributes(Report{Fields: fields}) {
		if strings.HasPrefix(string(attr.Key), "rfc6035.field.") {
			values[attr.Value.AsString()] = true
		}
	}
	for _, key := range suppressed {
		if values["value-of-"+key] || values[key] {
			t.Errorf("%s was not suppressed", key)
		}
	}
	for _, key := range kept {
		if !values["value-of-"+key] {
			t.Errorf("%s was suppressed", key)
		}
	}
}
