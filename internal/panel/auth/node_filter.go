package auth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// The answer to a token the owner has not allowed to see node addresses passes one more filter, whatever the handler did: every
// string in it, at any depth, has the exact addresses of the nodes cut out (CutText's names: node addresses, the IPv6 ones, the SSH
// hosts, the servers' own names, certificate pins). The handlers that know where an address stands leave the field empty and say
// address_hidden; this is for what they did not think of, fields added later included. It reads names from the database once per
// request, and only for such a token.

// filterWriter holds the answer of a handler until it is cleaned.
type filterWriter struct {
	w    http.ResponseWriter
	code int
	buf  bytes.Buffer
	over bool // the answer is longer than maxFiltered
}

// maxFiltered is the longest answer held to be cleaned: a token without the permission gets an error for a longer one.
const maxFiltered = 32 << 20

func (f *filterWriter) Header() http.Header { return f.w.Header() }

func (f *filterWriter) WriteHeader(code int) {
	if f.code == 0 {
		f.code = code
	}
}

func (f *filterWriter) Write(b []byte) (int, error) {
	if f.code == 0 {
		f.code = http.StatusOK
	}
	if f.buf.Len()+len(b) > maxFiltered {
		f.over = true
		return len(b), nil
	}
	return f.buf.Write(b)
}

// Flush does nothing: the answer is sent whole by finish.
func (f *filterWriter) Flush() {}

// serveFiltered serves next into w. For a call that must not show node addresses the answer is read first and cleaned.
func serveFiltered(ctx context.Context, w http.ResponseWriter, r *http.Request, next http.Handler, path string) {
	if !HidesNodeAddresses(ctx) {
		next.ServeHTTP(w, r)
		return
	}
	// gRPC and the streaming protocols carry text outside a body that can be cleaned. Such a call is refused before the
	// handler, so a change is never made and then answered with an error.
	if ct := strings.ToLower(r.Header.Get("Content-Type")); strings.HasPrefix(ct, "application/grpc") || strings.HasPrefix(ct, "application/connect+") {
		http.Error(w, "this token takes unary Connect calls only (JSON or proto)", http.StatusUnsupportedMediaType)
		return
	}
	r.Header.Del("Accept-Encoding") // the answer is cleaned as it is: no compression
	f := &filterWriter{w: w}
	next.ServeHTTP(f, r)
	f.finish(ctx, path)
}

// finish sends the held answer, cleaned. An answer it cannot read (not a unary JSON or proto answer of a known procedure) is
// replaced by an error: nothing goes out unchecked.
func (f *filterWriter) finish(ctx context.Context, path string) {
	code, body, h := f.code, f.buf.Bytes(), f.w.Header()
	if code == 0 {
		code = http.StatusOK
	}
	fail := func(msg string) {
		for _, k := range []string{"Content-Encoding", "Content-Length", "Content-Type", "Etag", "Last-Modified"} {
			h.Del(k)
		}
		http.Error(f.w, msg, http.StatusInternalServerError)
	}
	if f.over {
		fail("response too large for a filtered token")
		return
	}
	if len(body) > 0 {
		out, ok := cleanAnswer(ctx, path, code, h.Get("Content-Type"), h.Get("Content-Encoding"), body)
		if !ok {
			fail("internal error")
			return
		}
		body = out
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	f.w.WriteHeader(code)
	_, _ = f.w.Write(body)
}

func cleanAnswer(ctx context.Context, path string, code int, contentType, encoding string, body []byte) ([]byte, bool) {
	n, _ := ctx.Value(nodeNamesKey{}).(*nodeNames)
	if n == nil || encoding != "" && encoding != "identity" {
		return nil, false
	}
	names, ok := n.get()
	if !ok {
		return nil, false
	}
	cut := func(s string) string { return cutPrepared(s, names) }
	mt, _, _ := mime.ParseMediaType(contentType)
	switch {
	case mt == "application/json":
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		var v any
		if dec.Decode(&v) != nil {
			return []byte(cut(string(body))), true
		}
		if m, ok := v.(map[string]any); ok && code >= 400 {
			cutErrorDetails(m, cut)
		}
		v, changed := cutJSON(v, cut)
		if !changed {
			return body, true
		}
		var out bytes.Buffer
		enc := json.NewEncoder(&out)
		enc.SetEscapeHTML(false)
		if enc.Encode(v) != nil {
			return nil, false
		}
		return bytes.TrimRight(out.Bytes(), "\n"), true
	case strings.HasPrefix(mt, "text/"):
		return []byte(cut(string(body))), true
	case mt == "application/proto" && code == http.StatusOK:
		m := outputOf(path)
		if m == nil || proto.Unmarshal(body, m) != nil {
			return nil, false
		}
		if !cutProto(m.ProtoReflect(), cut) {
			return body, true
		}
		out, err := proto.Marshal(m)
		return out, err == nil
	}
	return nil, false
}

// outputOf is an empty answer message of the procedure at path ("/pkg.Service/Method"), nil when it is not known.
func outputOf(path string) proto.Message {
	svc, method, ok := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	if !ok {
		return nil
	}
	d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(svc))
	sd, isSvc := d.(protoreflect.ServiceDescriptor)
	if err != nil || !isSvc || sd.Methods().ByName(protoreflect.Name(method)) == nil {
		return nil
	}
	mt, err := protoregistry.GlobalTypes.FindMessageByName(sd.Methods().ByName(protoreflect.Name(method)).Output().FullName())
	if err != nil {
		return nil
	}
	return mt.New().Interface()
}

// cutErrorDetails drops from a Connect error the details whose bytes (a message in protobuf, base64 in the JSON) name an address: the
// text of a message is cut, but a name inside a packed detail could not be cut without the type.
func cutErrorDetails(m map[string]any, cut func(string) string) {
	details, _ := m["details"].([]any)
	keep := details[:0]
	for _, d := range details {
		dm, _ := d.(map[string]any)
		val, _ := dm["value"].(string)
		raw, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(val, "="))
		if err != nil || cut(string(raw)) != string(raw) {
			continue
		}
		keep = append(keep, d)
	}
	if details != nil {
		if len(keep) == 0 {
			delete(m, "details")
		} else {
			m["details"] = keep
		}
	}
}

// cutJSON applies cut to every string value under v (the keys are the schema, not data, and stay) and reports whether anything changed.
// Maps and lists are changed in place.
func cutJSON(v any, cut func(string) string) (any, bool) {
	switch x := v.(type) {
	case string:
		c := cut(x)
		return c, c != x
	case []any:
		changed := false
		for i, e := range x {
			var c bool
			x[i], c = cutJSON(e, cut)
			changed = changed || c
		}
		return x, changed
	case map[string]any:
		changed := false
		for k, e := range x {
			ne, c := cutJSON(e, cut)
			if c {
				x[k] = ne
				changed = true
			}
		}
		return x, changed
	}
	return v, false
}

// cutProto applies cut to every string field of m (lists, maps and nested messages included) and reports whether anything changed.
func cutProto(m protoreflect.Message, cut func(string) string) (changed bool) {
	type set struct {
		fd protoreflect.FieldDescriptor
		v  protoreflect.Value
	}
	var todo []set
	var later []func()
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsMap():
			mv := fd.MapValue()
			v.Map().Range(func(k protoreflect.MapKey, e protoreflect.Value) bool {
				switch {
				case mv.Kind() == protoreflect.StringKind:
					if c := cut(e.String()); c != e.String() {
						later = append(later, func() { v.Map().Set(k, protoreflect.ValueOfString(c)) })
						changed = true
					}
				case mv.Message() != nil:
					changed = cutProto(e.Message(), cut) || changed
				}
				return true
			})
		case fd.IsList():
			l := v.List()
			for i := 0; i < l.Len(); i++ {
				switch {
				case fd.Message() != nil:
					changed = cutProto(l.Get(i).Message(), cut) || changed
				case fd.Kind() == protoreflect.StringKind:
					if c := cut(l.Get(i).String()); c != l.Get(i).String() {
						l.Set(i, protoreflect.ValueOfString(c))
						changed = true
					}
				}
			}
		case fd.Message() != nil:
			changed = cutProto(v.Message(), cut) || changed
		case fd.Kind() == protoreflect.StringKind:
			if c := cut(v.String()); c != v.String() {
				todo = append(todo, set{fd, protoreflect.ValueOfString(c)})
				changed = true
			}
		}
		return true
	})
	for _, t := range todo {
		m.Set(t.fd, t.v)
	}
	for _, f := range later {
		f()
	}
	return changed
}
