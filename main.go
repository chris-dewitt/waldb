package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var create = regexp.MustCompile(`(?i)^CREATE +TABLE +kv *\( *id +INTEGER +PRIMARY +KEY *, *value +TEXT *\)$`)
var insert = regexp.MustCompile("(?i)^INSERT +INTO +kv +VALUES *[(] *(-?[0-9]+) *, *'((?:''|[^'\r\n])*)' *[)]$")
var query = regexp.MustCompile("(?i)^SELECT +value +FROM +kv +WHERE +id *= *(-?[0-9]+)$")

const limit = 65536

type database struct {
	file   *os.File
	rows   map[int64]string
	failed bool
}
type statement struct {
	op    string
	key   int64
	value string
}

func parse(s string) (statement, error) {
	if len(s) > limit || !utf8.ValidString(s) {
		return statement{}, errors.New("expected UTF-8 statement up to 65536 bytes")
	}
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), ";"))
	if create.MatchString(s) {
		return statement{op: "create"}, nil
	}
	m := insert.FindStringSubmatch(s)
	st := statement{op: "insert"}
	if m != nil {
		st.value = strings.ReplaceAll(m[2], "''", "'")
	} else {
		m = query.FindStringSubmatch(s)
		if m == nil {
			return statement{}, errors.New("unsupported syntax: expected CREATE TABLE kv, INSERT INTO kv VALUES or SELECT value FROM kv WHERE id = integer (see README)")
		}
		st.op = "select"
	}
	k, err := strconv.ParseInt(m[1], 10, 64)
	st.key = k
	return st, err
}

var le = binary.LittleEndian

func frame(s string) []byte {
	b := make([]byte, 12+len(s))
	copy(b, "WDB1")
	le.PutUint32(b[4:], uint32(len(s)))
	le.PutUint32(b[8:], crc32.ChecksumIEEE(b[:8]))
	copy(b[12:], s)
	return le.AppendUint32(b, crc32.ChecksumIEEE([]byte(s)))
}

func openDB(path string) (*database, error) {
	f, e := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if e != nil {
		return nil, e
	}
	d := &database{file: f}
	if e = d.recover(); e != nil {
		f.Close()
		return nil, e
	}
	return d, nil
}

func (d *database) recover() error {
	var off int64
	for {
		h := make([]byte, 12)
		n, e := io.ReadFull(d.file, h)
		if e == io.EOF {
			return nil
		}
		if e == io.ErrUnexpectedEOF {
			if string(h[:min(n, 4)]) != "WDB1"[:min(n, 4)] {
				return fmt.Errorf("invalid tail at %d", off)
			}
			if n >= 8 {
				size := le.Uint32(h[4:])
				if size == 0 || size > limit || string(h[8:n]) != string(le.AppendUint32(nil, crc32.ChecksumIEEE(h[:8]))[:n-8]) {
					return fmt.Errorf("bad partial header at %d", off)
				}
			}
			break
		}
		if e != nil {
			return e
		}
		size := le.Uint32(h[4:])
		if string(h[:4]) != "WDB1" || size == 0 || size > limit || le.Uint32(h[8:]) != crc32.ChecksumIEEE(h[:8]) {
			return fmt.Errorf("bad header at %d", off)
		}
		b := make([]byte, size+4)
		_, e = io.ReadFull(d.file, b)
		if e == io.EOF || e == io.ErrUnexpectedEOF {
			break
		}
		if e != nil {
			return e
		}
		if le.Uint32(b[size:]) != crc32.ChecksumIEEE(b[:size]) {
			return fmt.Errorf("bad checksum at %d", off)
		}
		if _, e = d.execute(string(b[:size]), true); e != nil {
			return fmt.Errorf("invalid WAL at %d: %w", off, e)
		}
		off += int64(16 + size)
	}
	if e := d.file.Truncate(off); e != nil {
		return e
	}
	return d.file.Sync()
}

func (d *database) execute(s string, replay bool) (string, error) {
	if d.failed {
		return "", errors.New("reopen after write failure")
	}
	st, e := parse(s)
	if e != nil {
		return "", e
	}
	if st.op == "create" {
		if d.rows != nil {
			return "", errors.New("table already exists")
		}
	} else {
		if d.rows == nil {
			return "", errors.New("create table kv first")
		}
		v, ok := d.rows[st.key]
		if st.op == "select" {
			if replay {
				return "", errors.New("read in WAL")
			}
			if !ok {
				return "", errors.New("key not found")
			}
			return v, nil
		}
		if ok {
			return "", errors.New("duplicate primary key")
		}
	}
	if !replay {
		if _, e = d.file.Seek(0, io.SeekEnd); e != nil {
			d.failed = true
			return "", e
		}
		if _, e = d.file.Write(frame(s)); e == nil {
			e = d.file.Sync()
		}
		if e != nil {
			d.failed = true
			return "", e
		}
	}
	if st.op == "create" {
		d.rows = make(map[int64]string)
	} else {
		d.rows[st.key] = st.value
	}
	return "OK", nil
}

func run(args []string) error {
	if len(args) != 2 {
		return errors.New("usage: waldb FILE SQL")
	}
	d, e := openDB(args[0])
	if e != nil {
		return e
	}
	v, e := d.execute(args[1], false)
	closeErr := d.file.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	fmt.Println(v)
	return nil
}
func main() {
	if e := run(os.Args[1:]); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
