// Command hostile is a module that misbehaves as its setting, or the
// operation or table it is called with, says.
package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/suprbdev/pdbcore/inflect"
	"github.com/suprbdev/pdbcore/plugin/wasm/guest"
)

var (
	retained [][]byte
	calls    int
)

func init() {
	guest.Register(guest.Plugin{
		Start: func(s guest.Settings) error {
			switch s.String("start") {
			case "refuse":
				return errors.New("no thanks")
			case "loop":
				loop()
			case "panic":
				panic("at start")
			}
			return nil
		},
		Inflect: func(_ inflect.Kind, in inflect.Input, name string) string {
			switch in.Table {
			case "empty":
				return ""
			case "control":
				return "a\nb"
			case "loop":
				loop()
			case "panic":
				panic("in a name")
			case "count":
				calls++
				return fmt.Sprint("call", calls)
			}
			return "x_" + name
		},
		BeforeRequest: before,
	})
}

func before(q guest.Request) guest.Decision {
	switch q.Operation {
	case "loop":
		loop()
	case "panic":
		panic("secret detail")
	case "memory":
		for {
			retained = append(retained, make([]byte, 1<<20))
		}
	case "huge":
		return guest.Decision{Message: strings.Repeat("x", 1<<20)}
	case "print":
		fmt.Println("hello from the plugin")
	case "flood":
		for range 5000 {
			fmt.Println("flood")
		}
	case "probe":
		return guest.Decision{Settings: probe()}
	case "echo":
		return guest.Decision{Reject: true, Message: fmt.Sprintf("%+v", q)}
	case "message":
		return guest.Decision{Reject: true, Reason: "too_long", Message: "line\nbreak \xff" + strings.Repeat("é", 1000)}
	case "reason":
		return guest.Decision{Reject: true, Reason: "Not Snake"}
	case "silent":
		return guest.Decision{Reject: true}
	case "undeclared":
		return guest.Decision{Settings: map[string]string{"app.other": "1"}}
	case "role":
		return guest.Decision{Settings: map[string]string{"role": "postgres"}}
	case "tx":
		return guest.Decision{ForceTx: true, Settings: map[string]string{"APP.Tenant": "7"}}
	}
	return guest.Decision{}
}

func loop() {
	for i := 0; ; i++ {
		if i < 0 {
			return
		}
	}
}

func probe() map[string]string {
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	_, err := os.ReadDir("/")
	return map[string]string{
		"random": hex.EncodeToString(id),
		"time":   time.Now().UTC().Format(time.RFC3339),
		"env":    fmt.Sprint(len(os.Environ())),
		"args":   fmt.Sprint(len(os.Args)),
		"fs":     fmt.Sprint(err != nil),
	}
}

func main() {}
