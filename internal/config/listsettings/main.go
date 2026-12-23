// Command listsettings prints every setting of the collector's configuration, one name a line.
// The docs check in CI compares this list with the settings table in docs/env-vars.md.
package main

import (
	"fmt"
	"os"
	"reflect"
	"strings"

	"github.com/rknightion/rfc6035-2otel/internal/config"
)

func main() {
	list("", reflect.TypeFor[config.Config]())
}

// list walks the YAML tags, so that a new field is listed without a change here.
func list(prefix string, t reflect.Type) {
	for field := range t.Fields() {
		key, _, _ := strings.Cut(field.Tag.Get("yaml"), ",")
		name := prefix + key
		switch {
		case field.Type.Kind() == reflect.Struct:
			list(name+".", field.Type)
		case field.Type.Kind() == reflect.Slice && field.Type.Elem().Kind() == reflect.Struct:
			list(name+"[].", field.Type.Elem())
		case field.Type.Kind() == reflect.Map:
			_, _ = fmt.Fprintln(os.Stdout, name+".<"+strings.TrimSuffix(key, "s")+">")
		default:
			_, _ = fmt.Fprintln(os.Stdout, name)
		}
	}
}
