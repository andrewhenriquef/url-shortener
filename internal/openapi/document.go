// Package openapi builds an OpenAPI document from the handlers a service registers.
package openapi

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/go-chi/chi/v5"
)

// Service is one listening address and the handler mounted on it.
type Service struct {
	URL         string
	Description string
	Handler     http.Handler
}

// Document calls every route on each service and records the response.
func Document(services ...Service) (*openapi3.T, error) {
	doc := &openapi3.T{
		OpenAPI: "3.1.0",
		Info: &openapi3.Info{
			Title:       "URL Shortener",
			Version:     "0.1.0",
			Description: "Generated from the handlers registered on the public port and the ops port.",
		},
		Paths: openapi3.NewPaths(),
	}

	seen := map[string]string{}
	for _, service := range services {
		routes, err := routesOf(service)
		if err != nil {
			return nil, err
		}
		// Stable route order keeps the generated YAML the same when chi lists routes differently.
		slices.SortFunc(routes, func(a, b route) int {
			return cmp.Or(strings.Compare(a.path, b.path), strings.Compare(a.method, b.method))
		})
		for _, route := range routes {
			key := route.method + " " + route.path
			if prev, ok := seen[key]; ok {
				return nil, fmt.Errorf("%s is registered on %s and %s", key, prev, service.URL)
			}
			seen[key] = service.URL

			op, err := operation(service, route)
			if err != nil {
				return nil, err
			}
			item := doc.Paths.Value(route.path)
			if item == nil {
				item = &openapi3.PathItem{}
				doc.Paths.Set(route.path, item)
			}
			item.SetOperation(route.method, op)
		}
	}
	return doc, nil
}

// walk is a seam for tests. chi.Walk does not fail for the routers this package sees.
var walk = chi.Walk

type route struct {
	method  string
	path    string
	handler http.Handler
}

func routesOf(service Service) ([]route, error) {
	lister, ok := service.Handler.(chi.Routes)
	if !ok {
		return nil, fmt.Errorf("%s: handler does not list routes", service.URL)
	}
	var routes []route
	err := walk(lister, func(method, path string, handler http.Handler, _ ...func(http.Handler) http.Handler) error {
		routes = append(routes, route{method: method, path: path, handler: handler})
		return nil
	})
	return routes, err
}

func operation(service Service, route route) (*openapi3.Operation, error) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(route.method, route.path, nil)
	route.handler.ServeHTTP(rec, req)

	media := mediaType(rec.Header().Get("Content-Type"))
	schema, err := schemaFor(media, rec.Body.Bytes())
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", route.method, route.path, err)
	}

	servers := openapi3.Servers{{
		URL:         service.URL,
		Description: service.Description,
	}}
	description := http.StatusText(rec.Code)
	op := &openapi3.Operation{
		OperationID: operationID(route.method, route.path),
		Summary:     route.method + " " + route.path,
		Servers:     &servers,
	}
	op.AddResponse(rec.Code, &openapi3.Response{
		Description: &description,
		Content: openapi3.Content{
			media: &openapi3.MediaType{Schema: openapi3.NewSchemaRef("", schema)},
		},
	})
	return op, nil
}

func operationID(method, path string) string {
	id := strings.ToLower(method)
	if path == "/" {
		return id + "Root"
	}
	for _, part := range strings.Split(strings.Trim(path, "/"), "/") {
		id += strings.ToUpper(part[:1]) + part[1:]
	}
	return id
}

func mediaType(header string) string {
	media, _, found := strings.Cut(header, ";")
	if found {
		media = strings.TrimSpace(media)
	}
	if media == "" {
		return "*/*"
	}
	return media
}

func schemaFor(media string, body []byte) (*openapi3.Schema, error) {
	if !isJSON(media) {
		return schemaWithConst(openapi3.TypeString, string(body)), nil
	}
	var value any
	if err := json.Unmarshal(body, &value); err != nil {
		return nil, fmt.Errorf("response is not JSON: %w", err)
	}
	return jsonSchema(value)
}

func isJSON(media string) bool {
	return media == "application/json" || strings.HasSuffix(media, "+json")
}

func jsonSchema(value any) (*openapi3.Schema, error) {
	switch v := value.(type) {
	case map[string]any:
		schema := openapi3.NewObjectSchema().WithoutAdditionalProperties()
		keys := make([]string, 0, len(v))
		props := make(map[string]*openapi3.Schema, len(v))
		for key, child := range v {
			built, err := jsonSchema(child)
			if err != nil {
				return nil, err
			}
			keys = append(keys, key)
			props[key] = built
		}
		slices.Sort(keys)
		return schema.WithProperties(props).WithRequired(keys), nil
	case []any:
		schema := openapi3.NewArraySchema()
		if len(v) == 0 {
			return schema, nil
		}
		// One recorded response: the first element defines the item schema.
		item, err := jsonSchema(v[0])
		if err != nil {
			return nil, err
		}
		schema.Items = openapi3.NewSchemaRef("", item)
		return schema, nil
	case string:
		return schemaWithConst(openapi3.TypeString, v), nil
	case bool:
		return schemaWithConst(openapi3.TypeBoolean, v), nil
	case float64:
		return schemaWithConst(openapi3.TypeNumber, v), nil
	case nil:
		return &openapi3.Schema{Type: &openapi3.Types{"null"}}, nil
	default:
		return nil, fmt.Errorf("unsupported JSON value %T", value)
	}
}

func schemaWithConst(typ string, value any) *openapi3.Schema {
	return &openapi3.Schema{
		Type:  &openapi3.Types{typ},
		Const: value,
	}
}
