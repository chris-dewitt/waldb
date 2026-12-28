package main

import (
	"os"
	"path/filepath"
	"testing"
)

const schema = "CREATE TABLE kv (id INTEGER PRIMARY KEY, value TEXT)"
const put = "INSERT INTO kv VALUES (-2, 'O''Brien')"
const get = "SELECT value FROM kv WHERE id=-2;"

func check(t testing.TB, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func TestSyntax(t *testing.T) {
	for _, s := range []string{"DROP TABLE kv", put + "; " + get, "INSERT INTO kv VALUES (1, 'broken)", "SELECT value FROM kv WHERE id=9223372036854775808"} {
		if _, e := parse(s); e == nil {
			t.Fatal(s)
		}
	}
}
func TestRestart(t *testing.T) {
	p := filepath.Join(t.TempDir(), "db")
	if run([]string{p, put}) == nil {
		t.Fatal("missing schema")
	}
	for _, s := range []string{schema, put} {
		check(t, run([]string{p, s}))
	}
	d, e := openDB(p)
	check(t, e)
	defer d.file.Close()
	for _, s := range []string{schema, put, "SELECT value FROM kv WHERE id=0"} {
		if _, e = d.execute(s, false); e == nil {
			t.Fatal(s)
		}
	}
	v, e := d.execute(get, false)
	check(t, e)
	if v != "O'Brien" {
		t.Fatal(v)
	}
}
func TestTornTail(t *testing.T) {
	p := filepath.Join(t.TempDir(), "db")
	for i := range len(frame(put)) {
		check(t, os.WriteFile(p, append(frame(schema), frame(put)[:i]...), 0600))
		check(t, run([]string{p, put}))
		check(t, run([]string{p, get}))
	}
}
func TestCorruption(t *testing.T) {
	p := filepath.Join(t.TempDir(), "db")
	for i := range len(frame(schema)) {
		b := frame(schema)
		b[i] ^= 1
		check(t, os.WriteFile(p, b, 0600))
		if d, e := openDB(p); e == nil {
			d.file.Close()
			t.Fatal(i)
		}
	}
}
func BenchmarkSelect(b *testing.B) {
	d := database{rows: map[int64]string{-2: "x"}}
	for b.Loop() {
		if _, e := d.execute(get, false); e != nil {
			b.Fatal(e)
		}
	}
}
func BenchmarkReplay(b *testing.B) {
	p := filepath.Join(b.TempDir(), "db")
	check(b, os.WriteFile(p, append(frame(schema), frame(put)...), 0600))
	for b.Loop() {
		d, e := openDB(p)
		if e != nil {
			b.Fatal(e)
		}
		d.file.Close()
	}
}
