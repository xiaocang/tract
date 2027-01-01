package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sync"

	tract "github.com/xiaocang/tract/examples/emitters/go"
)

func start(emit tract.Emit)  { emit("tck03.start", map[string]any{"step": 1}) }
func finish(emit tract.Emit) { emit("tck03.done", map[string]any{"ok": true}) }

func verifySourceRecords(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	expected := map[string]string{"tck03.start": "main.start", "tck03.nested": "main.nested", "tck03.async_done": "main.asyncDone", "tck03.done": "main.finish"}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var item struct {
			Type string `json:"type"`
			Kind string `json:"kind"`
			Name string `json:"name"`
			Src  struct {
				File string `json:"file"`
				Func string `json:"func"`
			} `json:"src"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &item); err != nil {
			return err
		}
		if want, ok := expected[item.Name]; ok {
			if item.Type != "event" || item.Kind != "emit" || item.Src.File != "conformance/emitter/drivers/go/main.go" || item.Src.Func != want {
				return fmt.Errorf("incorrect source for %s", item.Name)
			}
			delete(expected, item.Name)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if len(expected) != 0 {
		return fmt.Errorf("missing source events: %d", len(expected))
	}
	return nil
}

func nested(emit tract.Emit) { emit("tck03.nested", map[string]any{"step": 2}) }
func asyncDone(emit tract.Emit, done chan<- struct{}) {
	emit("tck03.async_done", map[string]any{"step": 3})
	close(done)
}
func main() {
	if len(os.Args) != 3 {
		panic("expected case and variant")
	}
	c, v := os.Args[1], os.Args[2]
	switch c {
	case "01":
		sentinel := &struct{ tag string }{"business-error"}
		defer func() {
			x := recover()
			if v == "business-error" && x != sentinel {
				fmt.Fprintln(os.Stderr, "TCK01-SENTINEL-REPLACED")
				os.Exit(3)
			}
			if x != nil && x != sentinel {
				panic(x)
			}
		}()
		tract.Scope("tck01.scope", func(emit tract.Emit) {
			fmt.Println("TCK01-CALLBACK-OK")
			emit("tck01.done", map[string]any{"bad": make(chan int)})
			if v == "business-error" {
				panic(sentinel)
			}
		})
	case "02":
		marker := "A"
		if v == "second" {
			marker = "B"
		}
		tract.Scope("tck02.scope", func(emit tract.Emit) { emit("tck02.marker", map[string]any{"which": marker}) })
	case "03":
		tract.Scope("tck03.scope", func(emit tract.Emit) {
			start(emit)
			nested(emit)
			done := make(chan struct{})
			go asyncDone(emit, done)
			<-done
			finish(emit)
		})
		if v != "root-outside" {
			if err := verifySourceRecords(os.Getenv("TRACT_EVIDENCE")); err != nil {
				panic(err)
			}
		}
	case "04":
		sentinel := &struct{ tag string }{"TCK04-SENTINEL-TCK04-SENTINEL-7f3a9c"}
		defer func() {
			if x := recover(); x != nil {
				if x != sentinel {
					fmt.Fprintln(os.Stderr, "TCK04-SENTINEL-REPLACED")
					os.Exit(3)
				}
				fmt.Fprintln(os.Stderr, sentinel.tag)
				panic(x)
			}
		}()
		tract.Scope("tck04.scope", func(emit tract.Emit) { emit("tck04.before", map[string]any{"phase": "before"}); panic(sentinel) })
	case "05":
		values := map[string]any{"null_field": nil, "zero": 0, "false_field": false, "empty": "", "num": 42, "num_str": "42", "nested": map[string]any{"a": 1, "b": []any{true, nil, "x"}}, "extra": "kept"}
		if v == "missing" {
			delete(values, "null_field")
		}
		if v == "coerced" {
			values["num"] = "42"
		}
		if v == "unsupported" {
			values = map[string]any{"num": 42, "bad": math.NaN()}
		}
		tract.Scope("tck05.scope", func(emit tract.Emit) {
			emit("tck05.values", values)
			if v == "unsupported" {
				emit("tck05.after", map[string]any{"continued": true})
			}
		})
	case "06":
		var opened, tagged, mid, done sync.WaitGroup
		opened.Add(4)
		tagged.Add(4)
		mid.Add(4)
		done.Add(4)
		closed := make([]chan struct{}, 5)
		for i := range closed {
			closed[i] = make(chan struct{})
		}
		close(closed[0])
		for i := 1; i <= 4; i++ {
			go func(i int) {
				defer done.Done()
				tract.Scope("tck06.scope", func(emit tract.Emit) {
					opened.Done()
					opened.Wait()
					emit("tck06.tag", map[string]any{"tag": i})
					tagged.Done()
					tagged.Wait()
					emit("tck06.mid", map[string]any{"tag": i})
					mid.Done()
					mid.Wait()
					emit("tck06.done", map[string]any{"tag": i})
					<-closed[i-1]
				})
				close(closed[i])
			}(i)
		}
		done.Wait()
	case "07":
		release := make(chan struct{})
		started := make(chan struct{})
		done := make(chan struct{})
		tract.AsyncScope("tck07.scope", func(_ tract.Emit, spawn tract.Spawn) {
			a := spawn("tck07.spawn")
			a.Emit("tck07.work.done", map[string]any{"n": 1})
			a.Finish()
			if v == "pending" {
				b := spawn("tck07.spawn")
				go func() { close(started); <-release; b.Emit("tck07.late", nil); b.Finish(); close(done) }()
				<-started
			}
		})
		if v == "pending" {
			close(release)
			<-done
		}
	case "08":
		values := []int{}
		switch v {
		case "bounded":
			values = []int{1, -2, 0, 2}
		case "over-positive":
			values = []int{3, 1}
		case "over-negative":
			values = []int{-3, 1}
		}
		tract.Scope("tck08.scope", func(emit tract.Emit) {
			for _, n := range values {
				emit("tck08.frame", map[string]any{"delta": n})
			}
		})
	default:
		panic("unsupported case")
	}
}
