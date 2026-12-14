package dbprobe

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"strings"
	"syscall"
	"testing"
	"time"
)

// --- builders / parsers (pure) ----------------------------------------------

func TestBuildPostgresStartup(t *testing.T) {
	pkt := buildPostgresStartup("alice", "mydb")
	if len(pkt) < 8 {
		t.Fatalf("short packet %d", len(pkt))
	}
	if n := binary.BigEndian.Uint32(pkt); int(n) != len(pkt) {
		t.Fatalf("length field %d != packet %d", n, len(pkt))
	}
	if code := binary.BigEndian.Uint32(pkt[4:]); code != 196608 {
		t.Fatalf("protocol code %d", code)
	}
	body := string(pkt[8:])
	if !strings.Contains(body, "user\x00alice\x00") || !strings.Contains(body, "database\x00mydb\x00") {
		t.Fatalf("params wrong: %q", body)
	}
	// Defaults.
	pkt = buildPostgresStartup("", "")
	if !strings.Contains(string(pkt), "user\x00postgres\x00") {
		t.Fatalf("default user wrong: %q", pkt[8:])
	}
}

func TestParsePostgresError(t *testing.T) {
	payload := []byte{'S', 'F', 'A', 'T', 'A', 'L', 0, 'C', '2', '8', 'P', '0', '1', 0,
		'M', 'p', 'a', 's', 's', 'w', 'o', 'r', 'd', 0, 0}
	sev, code, msg := parsePostgresError(payload)
	if sev != "FATAL" || code != "28P01" || msg != "password" {
		t.Fatalf("sev=%q code=%q msg=%q", sev, code, msg)
	}
}

func TestRespCommand(t *testing.T) {
	got := string(respCommand("AUTH", "user", "pw"))
	want := "*3\r\n$4\r\nAUTH\r\n$4\r\nuser\r\n$2\r\npw\r\n"
	if got != want {
		t.Fatalf("resp = %q, want %q", got, want)
	}
}

func TestBuildMongoHelloRoundTrip(t *testing.T) {
	pkt := buildMongoHello()
	if len(pkt) < 21 {
		t.Fatalf("short: %d", len(pkt))
	}
	if n := int(int32(binary.LittleEndian.Uint32(pkt))); n != len(pkt) {
		t.Fatalf("header length %d != packet %d", n, len(pkt))
	}
	if op := int32(binary.LittleEndian.Uint32(pkt[12:])); op != 2013 {
		t.Fatalf("opcode %d", op)
	}
	doc, err := extractBSONDoc(pkt[16:], 2013)
	if err != nil {
		t.Fatal(err)
	}
	res, err := parseBSON(doc)
	if err != nil {
		t.Fatalf("parse hello doc: %v", err)
	}
	if res.hasOK {
		t.Fatal("hello request should not contain ok field")
	}
}

// bson test-building helpers
func bsonElemDouble(name string, v float64) []byte {
	b := []byte{0x01}
	b = append(b, []byte(name+"\x00")...)
	var u [8]byte
	binary.LittleEndian.PutUint64(u[:], math.Float64bits(v))
	return append(b, u[:]...)
}
func bsonElemInt32(name string, v int32) []byte {
	b := []byte{0x10}
	b = append(b, []byte(name+"\x00")...)
	var u [4]byte
	binary.LittleEndian.PutUint32(u[:], uint32(v))
	return append(b, u[:]...)
}
func bsonElemString(name, v string) []byte {
	b := []byte{0x02}
	b = append(b, []byte(name+"\x00")...)
	var u [4]byte
	binary.LittleEndian.PutUint32(u[:], uint32(len(v)+1))
	b = append(b, u[:]...)
	b = append(b, []byte(v+"\x00")...)
	return b
}
func bsonDoc(elems ...[]byte) []byte {
	var body []byte
	for _, e := range elems {
		body = append(body, e...)
	}
	total := 4 + len(body) + 1
	out := make([]byte, 4)
	binary.LittleEndian.PutUint32(out, uint32(total))
	out = append(out, body...)
	return append(out, 0x00)
}

func TestParseBSON(t *testing.T) {
	doc := bsonDoc(
		bsonElemDouble("ok", 1.0),
		bsonElemInt32("maxWireVersion", 17),
		bsonElemString("hello", "myhost:27017"),
	)
	res, err := parseBSON(doc)
	if err != nil {
		t.Fatal(err)
	}
	if !res.hasOK || res.ok != 1 || !res.hasMaxWire || res.maxWireVersion != 17 {
		t.Fatalf("parsed wrong: %+v", res)
	}
	bad := bsonDoc([]byte{0x7E, 'x', 0x00})
	if _, err := parseBSON(bad); err == nil {
		t.Fatal("unknown type 0x7E should error")
	}
	if _, err := parseBSON([]byte{1, 2}); err == nil {
		t.Fatal("short doc should error")
	}
}

func TestClassifyDialError(t *testing.T) {
	st, det := classifyDialError(&net.DNSError{Name: "db.internal", Err: "no such host", IsNotFound: true})
	if st != "fail" || !strings.Contains(det, "cannot resolve") {
		t.Fatalf("dns: %s %q", st, det)
	}
	st, det = classifyDialError(fmt.Errorf("dial tcp 127.0.0.1:5432: %w", syscall.ECONNREFUSED))
	if st != "fail" || !strings.Contains(det, "connection refused") {
		t.Fatalf("refused: %s %q", st, det)
	}
}

// --- targets from env --------------------------------------------------------

func TestTargetsFromEnv(t *testing.T) {
	values := map[string]string{
		"DATABASE_URL": "postgres://alice:s3cr3t@db.internal:5544/appdb",
		"REDIS_URL":    "rediss://:pw123@cache:6380",
		"MONGODB_URI":  "mongodb+srv://u:p@cluster0.example.net/db",
	}
	targets, warnings := TargetsFromEnv(values)
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %+v", warnings)
	}
	if len(targets) != 3 {
		t.Fatalf("want 3 targets, got %+v", targets)
	}
	pg := targets[0]
	if pg.Service != "PostgreSQL" || pg.Host != "db.internal" || pg.Port != 5544 || pg.User != "alice" || pg.Pass != "s3cr3t" || pg.Database != "appdb" {
		t.Fatalf("pg target wrong: %+v", pg)
	}
	if strings.Contains(pg.Display(), "s3cr3t") || strings.Contains(pg.Display(), "alice") {
		t.Fatalf("Display leaks credentials: %s", pg.Display())
	}
	blob, _ := json.Marshal(pg)
	if strings.Contains(string(blob), "s3cr3t") {
		t.Fatalf("JSON leaks password: %s", blob)
	}
	redis := targets[1]
	if !redis.TLS || redis.Pass != "pw123" || redis.Port != 6380 {
		t.Fatalf("redis target wrong: %+v", redis)
	}
	mongo := targets[2]
	if !mongo.SRV || mongo.Port != 27017 {
		t.Fatalf("mongo target wrong: %+v", mongo)
	}
}

func TestTargetsFromEnvWarnings(t *testing.T) {
	values := map[string]string{
		"DATABASE_URL": "mysql://u:p@host/db",
		"REDIS_URL":    "postgres:///onlydb",
	}
	targets, warnings := TargetsFromEnv(values)
	if len(targets) != 0 || len(warnings) != 2 {
		t.Fatalf("targets=%+v warnings=%+v", targets, warnings)
	}
	for _, w := range warnings {
		if w.Status != "warn" {
			t.Fatalf("want warn: %+v", w)
		}
	}
	// Default ports fill in when URL omits port.
	targets, _ = TargetsFromEnv(map[string]string{"DATABASE_URL": "postgres://localhost/app"})
	if len(targets) != 1 || targets[0].Port != 5432 {
		t.Fatalf("default port wrong: %+v", targets)
	}
}

func TestMergeTargetsDedupesDefaults(t *testing.T) {
	env := []Target{{Service: "PostgreSQL", Scheme: "postgres", Host: "localhost", Port: 5432, Source: ".env DATABASE_URL"}}
	merged := MergeTargets(env)
	if len(merged) != 3 {
		t.Fatalf("want 3 (env pg + redis/mongo defaults), got %+v", merged)
	}
	if merged[0].Source != ".env DATABASE_URL" {
		t.Fatalf("env target should win: %+v", merged[0])
	}
}

// --- protocol probes over net.Pipe -------------------------------------------

func pgFrame(typ byte, payload []byte) []byte {
	out := []byte{typ}
	var u [4]byte
	binary.BigEndian.PutUint32(u[:], uint32(len(payload)+4))
	out = append(out, u[:]...)
	return append(out, payload...)
}

func readPGStartup(c net.Conn) {
	var lb [4]byte
	if _, err := io.ReadFull(c, lb[:]); err != nil {
		return
	}
	n := binary.BigEndian.Uint32(lb[:])
	if n > 4 && n < 1<<20 {
		_, _ = io.ReadFull(c, make([]byte, n-4))
	}
}

func pipeClient(server func(net.Conn)) net.Conn {
	client, srv := net.Pipe()
	go server(srv)
	return client
}

func TestProbePostgres(t *testing.T) {
	timeout := 500 * time.Millisecond

	// Trust auth: AuthenticationOk.
	c := pipeClient(func(s net.Conn) {
		defer s.Close()
		readPGStartup(s)
		var code [4]byte
		binary.BigEndian.PutUint32(code[:], 0)
		_, _ = s.Write(pgFrame('R', code[:]))
		time.Sleep(50 * time.Millisecond)
	})
	st, det := probePostgres(c, Target{User: "alice"}, timeout)
	c.Close()
	if st != "ok" || !strings.Contains(det, "trust") {
		t.Fatalf("trust: %s %q", st, det)
	}

	// MD5 auth requested.
	c = pipeClient(func(s net.Conn) {
		defer s.Close()
		readPGStartup(s)
		var code [4]byte
		binary.BigEndian.PutUint32(code[:], 5)
		_, _ = s.Write(pgFrame('R', code[:]))
		time.Sleep(50 * time.Millisecond)
	})
	st, det = probePostgres(c, Target{}, timeout)
	c.Close()
	if st != "ok" || !strings.Contains(det, "password authentication") {
		t.Fatalf("md5: %s %q", st, det)
	}

	// ErrorResponse.
	c = pipeClient(func(s net.Conn) {
		defer s.Close()
		readPGStartup(s)
		payload := []byte{'S', 'F', 'A', 'T', 'A', 'L', 0, 'C', '2', '8', 'P', '0', '1', 0,
			'M', 'p', 'a', 's', 's', 'w', 'o', 'r', 'd', 0, 0}
		_, _ = s.Write(pgFrame('E', payload))
		time.Sleep(50 * time.Millisecond)
	})
	st, det = probePostgres(c, Target{}, timeout)
	c.Close()
	if st != "warn" || !strings.Contains(det, "28P01") {
		t.Fatalf("error: %s %q", st, det)
	}

	// Garbage (some other service).
	c = pipeClient(func(s net.Conn) {
		defer s.Close()
		readPGStartup(s)
		_, _ = s.Write([]byte("HTTP/1.1 404 Not Found\r\n"))
		time.Sleep(50 * time.Millisecond)
	})
	st, det = probePostgres(c, Target{}, timeout)
	c.Close()
	if st != "warn" || !strings.Contains(det, "not PostgreSQL") {
		t.Fatalf("garbage: %s %q", st, det)
	}

	// Silent server: read timeout → fail.
	c = pipeClient(func(s net.Conn) {
		defer s.Close()
		readPGStartup(s)
		_, _ = io.Copy(io.Discard, s)
	})
	st, det = probePostgres(c, Target{}, 100*time.Millisecond)
	c.Close()
	if st != "fail" || !strings.Contains(det, "no response") {
		t.Fatalf("silent: %s %q", st, det)
	}
}

// redisServer simulates a Redis peer over net.Pipe.
func redisServer(s net.Conn, authedNeeded bool, expectPass string, gotPass *string) {
	defer s.Close()
	r := bufio.NewReader(s)
	authed := false
	readArgs := func(first string) ([]string, bool) {
		// first line already read (starts with * or is inline)
		if strings.HasPrefix(first, "*") {
			var n int
			if _, err := fmt.Sscanf(first, "*%d", &n); err != nil {
				return nil, false
			}
			args := []string{}
			for i := 0; i < n; i++ {
				if _, err := r.ReadString('\n'); err != nil { // $len line
					return nil, false
				}
				arg, err := r.ReadString('\n')
				if err != nil {
					return nil, false
				}
				args = append(args, strings.TrimRight(arg, "\r\n"))
			}
			return args, true
		}
		return []string{strings.TrimRight(first, "\r\n")}, true
	}
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		args, ok := readArgs(line)
		if !ok || len(args) == 0 {
			return
		}
		switch args[0] {
		case "PING":
			if authedNeeded && !authed {
				_, _ = s.Write([]byte("-NOAUTH Authentication required.\r\n"))
			} else {
				_, _ = s.Write([]byte("+PONG\r\n"))
			}
		case "AUTH":
			pw := args[len(args)-1]
			if gotPass != nil {
				*gotPass = pw
			}
			if pw == expectPass {
				authed = true
				_, _ = s.Write([]byte("+OK\r\n"))
			} else {
				_, _ = s.Write([]byte("-ERR invalid password\r\n"))
			}
		default:
			_, _ = s.Write([]byte("-ERR unknown command\r\n"))
		}
	}
}

func TestProbeRedis(t *testing.T) {
	// No auth needed.
	c := pipeClient(func(s net.Conn) { redisServer(s, false, "", nil) })
	st, det := probeRedis(c, Target{}, 500*time.Millisecond)
	c.Close()
	if st != "ok" || !strings.Contains(det, "PONG") {
		t.Fatalf("pong: %s %q", st, det)
	}

	// NOAUTH and no credentials in target.
	c = pipeClient(func(s net.Conn) { redisServer(s, true, "s3cret", nil) })
	st, det = probeRedis(c, Target{}, 500*time.Millisecond)
	c.Close()
	if st != "warn" || !strings.Contains(det, "NOAUTH") {
		t.Fatalf("noauth: %s %q", st, det)
	}

	// NOAUTH with password → AUTH → PONG.
	var gotPass string
	c = pipeClient(func(s net.Conn) { redisServer(s, true, "s3cret", &gotPass) })
	st, det = probeRedis(c, Target{Pass: "s3cret"}, 500*time.Millisecond)
	c.Close()
	if st != "ok" || !strings.Contains(det, "authenticated") {
		t.Fatalf("auth flow: %s %q", st, det)
	}
	if gotPass != "s3cret" {
		t.Fatalf("server received wrong password %q", gotPass)
	}
}

func mongoResponse(doc []byte) []byte {
	body := []byte{0, 0, 0, 0, 0x00}
	body = append(body, doc...)
	total := 16 + len(body)
	out := make([]byte, 0, total)
	var u [4]byte
	binary.LittleEndian.PutUint32(u[:], uint32(total))
	out = append(out, u[:]...)
	binary.LittleEndian.PutUint32(u[:], 7) // requestID
	out = append(out, u[:]...)
	binary.LittleEndian.PutUint32(u[:], 1) // responseTo
	out = append(out, u[:]...)
	binary.LittleEndian.PutUint32(u[:], 2013) // OP_MSG
	out = append(out, u[:]...)
	return append(out, body...)
}

func readMongoHello(s net.Conn) {
	var hdr [16]byte
	if _, err := io.ReadFull(s, hdr[:]); err != nil {
		return
	}
	n := int(int32(binary.LittleEndian.Uint32(hdr[:])))
	if n > 16 {
		_, _ = io.ReadFull(s, make([]byte, n-16))
	}
}

func TestProbeMongo(t *testing.T) {
	// Ready with maxWireVersion.
	c := pipeClient(func(s net.Conn) {
		defer s.Close()
		readMongoHello(s)
		doc := bsonDoc(bsonElemInt32("maxWireVersion", 21), bsonElemDouble("ok", 1.0))
		_, _ = s.Write(mongoResponse(doc))
		time.Sleep(50 * time.Millisecond)
	})
	st, det := probeMongo(c, Target{}, 500*time.Millisecond)
	c.Close()
	if st != "ok" || !strings.Contains(det, "maxWireVersion 21") {
		t.Fatalf("ready: %s %q", st, det)
	}

	// ok=0 with errmsg.
	c = pipeClient(func(s net.Conn) {
		defer s.Close()
		readMongoHello(s)
		doc := bsonDoc(bsonElemDouble("ok", 0.0), bsonElemString("errmsg", "not primary"))
		_, _ = s.Write(mongoResponse(doc))
		time.Sleep(50 * time.Millisecond)
	})
	st, det = probeMongo(c, Target{}, 500*time.Millisecond)
	c.Close()
	if st != "warn" || !strings.Contains(det, "not primary") {
		t.Fatalf("not-ok: %s %q", st, det)
	}

	// Wrong opcode back.
	c = pipeClient(func(s net.Conn) {
		defer s.Close()
		readMongoHello(s)
		var hdr [16]byte
		binary.LittleEndian.PutUint32(hdr[0:], 16)
		binary.LittleEndian.PutUint32(hdr[12:], 9999)
		_, _ = s.Write(hdr[:])
		time.Sleep(50 * time.Millisecond)
	})
	st, det = probeMongo(c, Target{}, 500*time.Millisecond)
	c.Close()
	if st != "warn" || !strings.Contains(det, "not MongoDB") {
		t.Fatalf("opcode: %s %q", st, det)
	}
}
