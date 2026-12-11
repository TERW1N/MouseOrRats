package api

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"datsescape/internal/game"
)

type schema struct {
	fields map[string]*schema
	item   *schema
}

var schemas sync.Map

func schemaFor(t reflect.Type) *schema {
	if t == reflect.TypeFor[game.EnemyMouse]() {
		t = reflect.TypeFor[EnemyMouse]()
	}
	if cached, ok := schemas.Load(t); ok {
		return cached.(*schema)
	}
	s := &schema{}
	switch t.Kind() {
	case reflect.Pointer:
		s = schemaFor(t.Elem())
	case reflect.Array, reflect.Slice:
		s.item = schemaFor(t.Elem())
	case reflect.Struct:
		if t != reflect.TypeFor[time.Time]() {
			s.fields = make(map[string]*schema)
			for i := 0; i < t.NumField(); i++ {
				f := t.Field(i)
				name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				if !f.IsExported() || name == "-" {
					continue
				}
				sub := schemaFor(f.Type)
				if f.Anonymous && name == "" {
					for k, v := range sub.fields {
						s.fields[k] = v
					}
				} else {
					if name == "" {
						name = f.Name
					}
					s.fields[name] = sub
				}
			}
		}
	}
	schemas.Store(t, s)
	return s
}

// UnknownKeys compares the raw JSON (before DTO fields are discarded) to the
// wire type. Optional arena fields are discovered from the DTO's JSON tags.
// Array indices collapse to [] so drift can be grouped across turns.
func UnknownKeys(raw []byte, dto any) ([]string, error) {
	var data any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	missing := make(map[string]bool)
	var walk func(any, *schema, string)
	walk = func(value any, s *schema, path string) {
		switch v := value.(type) {
		case map[string]any:
			for name, child := range v {
				key := name
				if path != "" {
					key = path + "." + name
				}
				var next *schema
				if s != nil {
					next = s.fields[name]
				}
				if next == nil {
					missing[key] = true
				}
				walk(child, next, key)
			}
		case []any:
			var item *schema
			if s != nil {
				item = s.item
			}
			for _, child := range v {
				walk(child, item, path+"[]")
			}
		}
	}
	walk(data, schemaFor(reflect.TypeOf(dto)), "")
	keys := make([]string, 0, len(missing))
	for k := range missing {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys, nil
}
