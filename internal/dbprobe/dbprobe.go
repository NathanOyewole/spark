// Package dbprobe answers "is the database actually ready?" — not just
// whether its port is open. For each target it opens a TCP connection and
// speaks just enough of the wire protocol to classify the peer:
//
//	ok    — ready (correct protocol, handshake accepted / auth requested)
//	warn  — something answered, but not ready as probed (wrong service on
//	        the port, auth required without credentials, startup rejected)
//	fail  — nothing there (refused / timeout / DNS failure)
//
// PostgreSQL: StartupMessage, then read Authentication/Error responses.
// Redis:      PING, with RESP AUTH when the target carries a password.
// MongoDB:    OP_MSG {hello: 1, helloOk: true}, parse the BSON reply.
//
// Credentials from URLs are used for auth attempts but never included in
// results, display strings, or JSON (fields are tagged json:"-").
package dbprobe

import (
	"bufio"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"os"
	"strings"
	"time"
)

type Target struct {
	Service  string `json:"service"` // PostgreSQL | Redis | MongoDB
	Scheme   string `json:"scheme"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Database string `json:"-"`
	User     string `json:"-"`
	Pass     string `json:"-"`
	TLS      bool   `json:"tls,omitempty"`
	SRV      bool   `json:"srv,omitempty"`
	Source   string `json:"source"`
}

func (t Target) Endpoint() string {
	return net.JoinHostPort(t.Host, fmt.Sprintf("%d", t.Port))
}

// Display never includes userinfo, database, or query — safe to print.
func (t Target) Display() string {
	return fmt.Sprintf("%s://%s", t.Scheme, t.Endpoint())
}

type Result struct {
	Service string `json:"service"`
	Target  string `json:"target"`
	Status  string `json:"status"` // ok | warn | fail
	Detail  string `json:"detail"`
	Source  string `json:"source"`
}

var defaultPorts = map[string]int{
	"PostgreSQL": 5432,
	"Redis":      6379,
	"MongoDB":    27017,
}

// DefaultTargets are the well-known local endpoints.
func DefaultTargets() []Target {
	return []Target{
		{Service: "PostgreSQL", Scheme: "postgres", Host: "localhost", Port: 5432, Source: "default port"},
		{Service: "Redis", Scheme: "redis", Host: "localhost", Port: 6379, Source: "default port"},
		{Service: "MongoDB", Scheme: "mongodb", Host: "localhost", Port: 27017, Source: "default port"},
	}
}

// TargetsFromEnv builds targets from DATABASE_URL / REDIS_URL /
// MONGO_URL / MONGODB_URI values. Unsupported schemes for a key yield a
// warn Result (not a target) so misconfiguration is visible.
func TargetsFromEnv(values map[string]string) (targets []Target, warnings []Result) {
	type spec struct {
		key     string
		service string
		schemes []string
		defPort int
	}
	specs := []spec{
		{"DATABASE_URL", "PostgreSQL", []string{"postgres", "postgresql"}, 5432},
		{"REDIS_URL", "Redis", []string{"redis", "rediss"}, 6379},
		{"MONGO_URL", "MongoDB", []string{"mongodb", "mongodb+srv"}, 27017},
		{"MONGODB_URI", "MongoDB", []string{"mongodb", "mongodb+srv"}, 27017},
	}
	for _, sp := range specs {
		raw := strings.TrimSpace(values[sp.key])
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil {
			warnings = append(warnings, Result{Service: sp.service, Target: "(unparseable)", Status: "warn",
				Detail: fmt.Sprintf("%s in .env could not be parsed as a URL", sp.key), Source: ".env " + sp.key})
			continue
		}
		scheme := strings.ToLower(u.Scheme)
		supported := false
		for _, s := range sp.schemes {
			if scheme == s {
				supported = true
			}
		}
		host := u.Hostname()
		port := sp.defPort
		if p := u.Port(); p != "" {
			var n int
			if _, err := fmt.Sscanf(p, "%d", &n); err == nil && n > 0 {
				port = n
			}
		}
		display := fmt.Sprintf("%s://%s", scheme, net.JoinHostPort(host, fmt.Sprintf("%d", port)))
		if !supported {
			warnings = append(warnings, Result{Service: sp.service, Target: display, Status: "warn",
				Detail: fmt.Sprintf("unsupported scheme %q for %s (spark db checks PostgreSQL/Redis/MongoDB)", scheme, sp.key),
				Source: ".env " + sp.key})
			continue
		}
		if host == "" {
			// e.g. postgres:///db — unix-socket style, no TCP endpoint.
			warnings = append(warnings, Result{Service: sp.service, Target: display, Status: "warn",
				Detail: "URL has no TCP host (unix socket?) — not probed", Source: ".env " + sp.key})
			continue
		}
		t := Target{
			Service:  sp.service,
			Scheme:   scheme,
			Host:     host,
			Port:     port,
			Database: strings.TrimPrefix(u.Path, "/"),
			Source:   ".env " + sp.key,
			TLS:      scheme == "rediss",
			SRV:      scheme == "mongodb+srv",
		}
		if u.User != nil {
			t.User = u.User.Username()
			if pw, ok := u.User.Password(); ok {
				t.Pass = pw
			}
		}
		targets = append(targets, t)
	}
	return targets, warnings
}

// MergeTargets unions env targets with defaults (dedupe by service+endpoint;
// env wins and keeps its credentials/source label).
func MergeTargets(envTargets []Target) []Target {
	seen := map[string]bool{}
	var out []Target
	for _, t := range envTargets {
		key := t.Service + "|" + t.Endpoint()
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, t)
	}
	for _, t := range DefaultTargets() {
		key := t.Service + "|" + t.Endpoint()
		if !seen[key] {
			out = append(out, t)
		}
	}
	return out
}

type connLike interface {
	io.Reader
	io.Writer
	SetDeadline(time.Time) error
	Close() error
}

func classifyDialError(err error) (status, detail string) {
	var dnsErr *net.DNSError
	switch {
	case errors.As(err, &dnsErr):
		return "fail", fmt.Sprintf("cannot resolve %s (%s)", dnsErr.Name, dnsErr.Err)
	case os.IsTimeout(err):
		return "fail", "no response within timeout — host unreachable or filtered"
	case strings.Contains(err.Error(), "connection refused"):
		return "fail", "down — connection refused"
	default:
		return "fail", "cannot connect — " + truncate(err.Error(), 120)
	}
}

// Probe dials the target and runs its protocol handshake.
func Probe(t Target, timeout time.Duration) Result {
	res := Result{Service: t.Service, Target: t.Display(), Source: t.Source}
	host, port := t.Host, t.Port
	if t.SRV {
		_, addrs, err := net.LookupSRV("mongodb", "tcp", host)
		if err != nil || len(addrs) == 0 {
			res.Status, res.Detail = "fail", fmt.Sprintf("DNS SRV lookup for %s failed", host)
			return res
		}
		host, port = addrs[0].Target, int(addrs[0].Port)
		res.Target = fmt.Sprintf("%s://%s", t.Scheme, net.JoinHostPort(host, fmt.Sprintf("%d", port)))
	}
	endpoint := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	dialer := net.Dialer{Timeout: timeout}
	var conn connLike
	if t.TLS {
		c, derr := tls.DialWithDialer(&dialer, "tcp", endpoint, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		if derr != nil {
			res.Status, res.Detail = "warn", "TLS handshake failed: "+truncate(derr.Error(), 120)
			return res
		}
		conn = c
	} else {
		c, derr := dialer.Dial("tcp", endpoint)
		if derr != nil {
			res.Status, res.Detail = classifyDialError(derr)
			return res
		}
		conn = c
	}
	defer conn.Close()

	switch t.Service {
	case "PostgreSQL":
		res.Status, res.Detail = probePostgres(conn, t, timeout)
	case "Redis":
		res.Status, res.Detail = probeRedis(conn, t, timeout)
	case "MongoDB":
		res.Status, res.Detail = probeMongo(conn, t, timeout)
	default:
		res.Status, res.Detail = "warn", "unknown service"
	}
	return res
}

func truncate(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func setDeadline(c connLike, timeout time.Duration) {
	_ = c.SetDeadline(time.Now().Add(timeout))
}

func isTimeout(err error) bool {
	return os.IsTimeout(err) || errors.Is(err, os.ErrDeadlineExceeded)
}

// --- PostgreSQL --------------------------------------------------------------

func buildPostgresStartup(user, database string) []byte {
	if user == "" {
		user = "postgres"
	}
	if database == "" {
		database = "postgres"
	}
	var body []byte
	var u32 [4]byte
	binary.BigEndian.PutUint32(u32[:], 196608) // protocol 3.0
	body = append(body, u32[:]...)
	body = append(body, []byte("user\x00"+user+"\x00")...)
	body = append(body, []byte("database\x00"+database+"\x00")...)
	body = append(body, 0)
	var out []byte
	var lb [4]byte
	binary.BigEndian.PutUint32(lb[:], uint32(len(body)+4))
	out = append(out, lb[:]...)
	out = append(out, body...)
	return out
}

func parsePostgresError(payload []byte) (severity, code, message string) {
	// Fields: sequence of (1-byte code, NUL-terminated string), 0 terminator.
	for len(payload) > 0 {
		field := payload[0]
		payload = payload[1:]
		if field == 0 {
			break
		}
		end := len(payload)
		for i, b := range payload {
			if b == 0 {
				end = i
				break
			}
		}
		val := string(payload[:end])
		switch field {
		case 'S', 'V':
			if severity == "" {
				severity = val
			}
		case 'C':
			code = val
		case 'M':
			message = val
		}
		if end+1 > len(payload) {
			break
		}
		payload = payload[end+1:]
	}
	return severity, code, message
}

func probePostgres(conn connLike, t Target, timeout time.Duration) (string, string) {
	setDeadline(conn, timeout)
	if _, err := conn.Write(buildPostgresStartup(t.User, t.Database)); err != nil {
		return "fail", "write failed: " + truncate(err.Error(), 100)
	}
	for i := 0; i < 8; i++ {
		setDeadline(conn, timeout)
		var hdr [5]byte
		if _, err := io.ReadFull(conn, hdr[:]); err != nil {
			if isTimeout(err) {
				return "fail", fmt.Sprintf("no response within %s — server may be starting or not PostgreSQL", timeout)
			}
			return "warn", "connection closed without a PostgreSQL response"
		}
		typ := hdr[0]
		msgLen := binary.BigEndian.Uint32(hdr[1:])
		if msgLen < 4 || msgLen > 16<<20 {
			return "warn", fmt.Sprintf("accepted TCP but response is not PostgreSQL (bad message length %d)", msgLen)
		}
		payload := make([]byte, msgLen-4)
		if _, err := io.ReadFull(conn, payload); err != nil {
			if isTimeout(err) {
				return "fail", fmt.Sprintf("truncated response (timeout after %s)", timeout)
			}
			return "warn", "truncated PostgreSQL response"
		}
		switch typ {
		case 'R': // Authentication request/ok
			if len(payload) < 4 {
				return "warn", "malformed PostgreSQL authentication message"
			}
			sub := binary.BigEndian.Uint32(payload)
			switch sub {
			case 0:
				return "ok", "ready (trust authentication accepted)"
			case 3, 5:
				return "ok", "ready (password authentication required)"
			case 10, 11, 12:
				return "ok", "ready (SASL authentication required)"
			default:
				return "ok", fmt.Sprintf("ready (authentication requested, method %d)", sub)
			}
		case 'E':
			sev, code, msg := parsePostgresError(payload)
			detail := "responding as PostgreSQL but startup rejected"
			if sev != "" || msg != "" {
				detail += fmt.Sprintf(": %s %s", sev, truncate(msg, 100))
				if code != "" {
					detail += fmt.Sprintf(" (%s)", code)
				}
			}
			return "warn", detail
		case 'S', 'N', 'K': // ParameterStatus / Notice / BackendKeyData: keep reading
			continue
		case 'Z':
			return "ok", "ready (ReadyForQuery)"
		default:
			return "warn", fmt.Sprintf("accepted TCP but response is not PostgreSQL (unexpected message %q)", string(typ))
		}
	}
	return "warn", "accepted TCP but PostgreSQL handshake did not complete"
}

// --- Redis -------------------------------------------------------------------

func respCommand(args ...string) []byte {
	var b []byte
	b = append(b, []byte(fmt.Sprintf("*%d\r\n", len(args)))...)
	for _, a := range args {
		b = append(b, []byte(fmt.Sprintf("$%d\r\n%s\r\n", len(a), a))...)
	}
	return b
}

func readLine(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	line = strings.TrimRight(line, "\r\n")
	if len(line) > 4096 {
		line = line[:4096]
	}
	return line, err
}

func probeRedis(conn connLike, t Target, timeout time.Duration) (string, string) {
	setDeadline(conn, timeout)
	if _, err := conn.Write(respCommand("PING")); err != nil {
		return "fail", "write failed: " + truncate(err.Error(), 100)
	}
	r := bufio.NewReader(conn)
	setDeadline(conn, timeout)
	line, err := readLine(r)
	if err != nil {
		return redisReadErr(err, timeout)
	}
	switch {
	case line == "+PONG":
		return "ok", "ready (PING → PONG)"
	case strings.HasPrefix(line, "-NOAUTH"):
		if t.Pass == "" && t.User == "" {
			return "warn", "ready but requires authentication (NOAUTH)"
		}
		// Authenticate (RESP array), then PING again.
		var auth []byte
		if t.User != "" {
			auth = respCommand("AUTH", t.User, t.Pass)
		} else {
			auth = respCommand("AUTH", t.Pass)
		}
		setDeadline(conn, timeout)
		if _, err := conn.Write(auth); err != nil {
			return "warn", "AUTH write failed: " + truncate(err.Error(), 80)
		}
		setDeadline(conn, timeout)
		line, err = readLine(r)
		if err != nil {
			return redisReadErr(err, timeout)
		}
		if line != "+OK" {
			return "warn", "ready but AUTH rejected: " + truncate(line, 100)
		}
		setDeadline(conn, timeout)
		if _, err := conn.Write(respCommand("PING")); err != nil {
			return "warn", "ready but post-AUTH PING write failed"
		}
		setDeadline(conn, timeout)
		line, err = readLine(r)
		if err != nil {
			return redisReadErr(err, timeout)
		}
		if line == "+PONG" {
			return "ok", "ready (authenticated, PING → PONG)"
		}
		return "warn", "ready but post-AUTH PING reply unexpected: " + truncate(line, 100)
	case strings.HasPrefix(line, "-ERR"):
		return "warn", "responding like Redis but PING rejected: " + truncate(line, 100)
	case strings.HasPrefix(line, "-"):
		return "warn", "responding like Redis but PING returned an error: " + truncate(line, 100)
	default:
		return "warn", "accepted TCP but response is not Redis: " + truncate(line, 80)
	}
}

func redisReadErr(err error, timeout time.Duration) (string, string) {
	if isTimeout(err) {
		return "fail", fmt.Sprintf("no response within %s — server may be starting or not Redis", timeout)
	}
	return "warn", "connection closed without a Redis response"
}

// --- MongoDB -----------------------------------------------------------------

func buildBSONHello() []byte {
	// {hello: int32(1), helloOk: bool(true)}
	var body []byte
	body = append(body, 0x10)
	body = append(body, []byte("hello\x00")...)
	var i32 [4]byte
	binary.LittleEndian.PutUint32(i32[:], 1)
	body = append(body, i32[:]...)
	body = append(body, 0x08)
	body = append(body, []byte("helloOk\x00")...)
	body = append(body, 0x01)
	total := 4 + len(body) + 1
	doc := make([]byte, 0, total)
	var lb [4]byte
	binary.LittleEndian.PutUint32(lb[:], uint32(total))
	doc = append(doc, lb[:]...)
	doc = append(doc, body...)
	doc = append(doc, 0x00)
	return doc
}

func buildMongoHello() []byte {
	doc := buildBSONHello()
	total := 16 + 4 + 1 + len(doc) // header + flags + section kind + doc
	out := make([]byte, 0, total)
	var tmp [4]byte
	binary.LittleEndian.PutUint32(tmp[:], uint32(total))
	out = append(out, tmp[:]...)
	binary.LittleEndian.PutUint32(tmp[:], 1) // requestID
	out = append(out, tmp[:]...)
	binary.LittleEndian.PutUint32(tmp[:], 0) // responseTo
	out = append(out, tmp[:]...)
	binary.LittleEndian.PutUint32(tmp[:], 2013) // OP_MSG
	out = append(out, tmp[:]...)
	out = append(out, 0, 0, 0, 0) // flags bits
	out = append(out, 0x00)       // section kind: body
	out = append(out, doc...)
	return out
}

type bsonResult struct {
	ok             float64
	hasOK          bool
	maxWireVersion int64
	hasMaxWire     bool
	errmsg         string
}

// parseBSON extracts ok / maxWireVersion / errmsg from a BSON document.
// It skips values generically; unknown element types are an error.
func parseBSON(doc []byte) (bsonResult, error) {
	var res bsonResult
	if len(doc) < 5 {
		return res, fmt.Errorf("document too short")
	}
	if int(binary.LittleEndian.Uint32(doc)) != len(doc) {
		return res, fmt.Errorf("document length mismatch")
	}
	pos := 4
	readCString := func() (string, error) {
		end := pos
		for end < len(doc) && doc[end] != 0 {
			end++
		}
		if end >= len(doc) {
			return "", fmt.Errorf("unterminated cstring")
		}
		s := string(doc[pos:end])
		pos = end + 1
		return s, nil
	}
	skip := func(n int) error {
		if n < 0 || pos+n > len(doc) {
			return fmt.Errorf("truncated value")
		}
		pos += n
		return nil
	}
	for {
		if pos >= len(doc) {
			return res, fmt.Errorf("missing terminator")
		}
		typ := doc[pos]
		pos++
		if typ == 0 {
			break
		}
		name, err := readCString()
		if err != nil {
			return res, err
		}
		switch typ {
		case 0x01: // double
			if pos+8 > len(doc) {
				return res, fmt.Errorf("truncated double")
			}
			v := math.Float64frombits(binary.LittleEndian.Uint64(doc[pos:]))
			pos += 8
			if name == "ok" {
				res.ok, res.hasOK = v, true
			}
		case 0x02, 0x0D: // string / javascript
			if pos+4 > len(doc) {
				return res, fmt.Errorf("truncated string")
			}
			n := int(int32(binary.LittleEndian.Uint32(doc[pos:])))
			if n < 1 || pos+4+n > len(doc) {
				return res, fmt.Errorf("bad string length")
			}
			s := string(doc[pos+4 : pos+4+n-1])
			pos += 4 + n
			if name == "errmsg" {
				res.errmsg = s
			}
		case 0x03, 0x04: // embedded doc / array
			if pos+4 > len(doc) {
				return res, fmt.Errorf("truncated doc")
			}
			n := int(int32(binary.LittleEndian.Uint32(doc[pos:])))
			if err := skip(n); err != nil {
				return res, err
			}
		case 0x05: // binary
			if pos+5 > len(doc) {
				return res, fmt.Errorf("truncated binary")
			}
			n := int(int32(binary.LittleEndian.Uint32(doc[pos:])))
			if err := skip(4 + 1 + n); err != nil {
				return res, err
			}
		case 0x07: // ObjectId
			if err := skip(12); err != nil {
				return res, err
			}
		case 0x08: // bool
			if pos+1 > len(doc) {
				return res, fmt.Errorf("truncated bool")
			}
			pos++
		case 0x09, 0x11, 0x12: // datetime / timestamp / int64
			if pos+8 > len(doc) {
				return res, fmt.Errorf("truncated 64-bit")
			}
			if typ == 0x12 && (name == "ok" || name == "maxWireVersion") {
				v := int64(binary.LittleEndian.Uint64(doc[pos:]))
				if name == "ok" {
					res.ok, res.hasOK = float64(v), true
				} else {
					res.maxWireVersion, res.hasMaxWire = v, true
				}
			}
			pos += 8
		case 0x0A: // null
		case 0x0B: // regex: two cstrings
			if _, err := readCString(); err != nil {
				return res, err
			}
			if _, err := readCString(); err != nil {
				return res, err
			}
		case 0x10: // int32
			if pos+4 > len(doc) {
				return res, fmt.Errorf("truncated int32")
			}
			v := int32(binary.LittleEndian.Uint32(doc[pos:]))
			pos += 4
			if name == "ok" {
				res.ok, res.hasOK = float64(v), true
			} else if name == "maxWireVersion" {
				res.maxWireVersion, res.hasMaxWire = int64(v), true
			}
		case 0x0F: // javascript with scope
			if pos+4 > len(doc) {
				return res, fmt.Errorf("truncated code_w_scope")
			}
			n := int(int32(binary.LittleEndian.Uint32(doc[pos:])))
			if err := skip(n); err != nil {
				return res, err
			}
		case 0x13: // decimal128
			if err := skip(16); err != nil {
				return res, err
			}
		case 0xFF, 0x7F: // min/max key
		default:
			return res, fmt.Errorf("unknown BSON type 0x%02x", typ)
		}
	}
	return res, nil
}

func probeMongo(conn connLike, t Target, timeout time.Duration) (string, string) {
	setDeadline(conn, timeout)
	if _, err := conn.Write(buildMongoHello()); err != nil {
		return "fail", "write failed: " + truncate(err.Error(), 100)
	}
	setDeadline(conn, timeout)
	var hdr [16]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		if isTimeout(err) {
			return "fail", fmt.Sprintf("no response within %s — server may be starting or not MongoDB", timeout)
		}
		return "warn", "connection closed without a MongoDB response"
	}
	msgLen := int(int32(binary.LittleEndian.Uint32(hdr[:])))
	opcode := int32(binary.LittleEndian.Uint32(hdr[12:]))
	if msgLen < 16 || msgLen > 48<<20 {
		return "warn", fmt.Sprintf("accepted TCP but response is not MongoDB (bad message length %d)", msgLen)
	}
	if opcode != 2013 && opcode != 1 {
		return "warn", fmt.Sprintf("accepted TCP but response opcode %d is not MongoDB", opcode)
	}
	body := make([]byte, msgLen-16)
	setDeadline(conn, timeout)
	if _, err := io.ReadFull(conn, body); err != nil {
		if isTimeout(err) {
			return "fail", fmt.Sprintf("truncated response (timeout after %s)", timeout)
		}
		return "warn", "truncated MongoDB response"
	}
	doc, err := extractBSONDoc(body, opcode)
	if err != nil {
		return "warn", "responded with MongoDB framing but body unparseable: " + truncate(err.Error(), 80)
	}
	res, err := parseBSON(doc)
	if err != nil {
		return "warn", "MongoDB response BSON unparseable: " + truncate(err.Error(), 80)
	}
	if !res.hasOK {
		return "warn", "MongoDB hello reply had no 'ok' field"
	}
	if res.ok != 1 {
		detail := "responded but hello not ok"
		if res.errmsg != "" {
			detail += ": " + truncate(res.errmsg, 100)
		}
		return "warn", detail
	}
	detail := "ready (hello ok"
	if res.hasMaxWire {
		detail += fmt.Sprintf(", maxWireVersion %d", res.maxWireVersion)
	}
	return "ok", detail + ")"
}

// extractBSONDoc pulls the first BSON document out of an OP_MSG (2013)
// or OP_REPLY (1) message body.
func extractBSONDoc(body []byte, opcode int32) ([]byte, error) {
	if opcode == 2013 {
		if len(body) < 5 {
			return nil, fmt.Errorf("OP_MSG body too short")
		}
		kind := body[4]
		switch kind {
		case 0x00: // body section
			return body[5:], nil
		case 0x01: // document sequence: size, identifier cstring, docs…
			if len(body) < 9 {
				return nil, fmt.Errorf("document sequence too short")
			}
			seqLen := int(int32(binary.LittleEndian.Uint32(body[5:])))
			if seqLen < 4 || 5+seqLen > len(body) {
				return nil, fmt.Errorf("document sequence length bad")
			}
			seq := body[9 : 5+seqLen]
			end := 0
			for end < len(seq) && seq[end] != 0 {
				end++
			}
			if end+1 >= len(seq) {
				return nil, fmt.Errorf("document sequence identifier bad")
			}
			return seq[end+1:], nil
		default:
			return nil, fmt.Errorf("unknown OP_MSG section kind %d", kind)
		}
	}
	// OP_REPLY: flags(4) cursor(8) startingFrom(4) numberReturned(4), then docs.
	if len(body) < 20 {
		return nil, fmt.Errorf("OP_REPLY body too short")
	}
	return body[20:], nil
}
