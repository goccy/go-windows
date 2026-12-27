// Command program is the Windows program the tests run.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

func main() {
	if err := run(os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(command string, args []string) error {
	switch command {
	case "describe":
		// How it was started, as JSON.
		dir, err := os.Getwd()
		if err != nil {
			return err
		}
		env := map[string]string{}
		for _, entry := range os.Environ() {
			name, value, _ := strings.Cut(entry, "=")
			env[strings.ToUpper(name)] = value
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"Args": args, "Dir": dir, "Env": env})
	case "exit":
		code, err := strconv.Atoi(args[0])
		if err != nil {
			return err
		}
		os.Exit(code)
	case "cat":
		_, err := io.Copy(os.Stdout, os.Stdin)
		return err
	case "both":
		fmt.Println("to stdout")
		fmt.Fprintln(os.Stderr, "to stderr")
	case "read":
		data, err := os.ReadFile(args[0])
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(data)
		return err
	case "write":
		return os.WriteFile(args[0], []byte(args[1]), 0o644)
	case "wait":
		fmt.Println("waiting")
		time.Sleep(time.Hour)
	case "streams":
		// Whether there is a console, and whether the standard streams are
		// pipes that take what Node.js asks of one.
		kernel32 := syscall.NewLazyDLL("kernel32.dll")
		codePage, _, _ := kernel32.NewProc("GetConsoleCP").Call()
		fmt.Println("console", codePage != 0)
		for _, file := range []*os.File{os.Stdin, os.Stdout, os.Stderr} {
			mode := uint32(0) // PIPE_READMODE_BYTE | PIPE_WAIT
			ok, _, _ := kernel32.NewProc("SetNamedPipeHandleState").Call(file.Fd(), uintptr(unsafe.Pointer(&mode)), 0, 0)
			fmt.Println("pipe", ok != 0)
		}
	case "leave":
		// A child that outlives this program.
		return exec.Command(os.Args[0], args...).Start()
	case "child":
		// The exit code of a child, which it waits for.
		err := exec.Command(os.Args[0], "exit", args[0]).Run()
		fmt.Println(err)
	case "unaligned":
		// A read of memory at an address that is no multiple of its size.
		numbers := [2]uint64{1 << 32, 2}
		fmt.Printf("%#x\n", *(*uint64)(unsafe.Add(unsafe.Pointer(&numbers), 4)))
	case "bare":
		// A child that is given no environment.
		child := exec.Command(os.Args[0], args...)
		child.Env = []string{}
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		return child.Run()
	case "get":
		response, err := http.Get(args[0])
		if err != nil {
			return err
		}
		defer response.Body.Close()
		_, err = io.Copy(os.Stdout, response.Body)
		return err
	case "serve":
		return http.ListenAndServe(args[0], http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, "served %s", r.URL.Path)
		}))
	case "line":
		// Lines typed on a console, up to "hello".
		lines := bufio.NewScanner(os.Stdin)
		for lines.Scan() {
			fmt.Printf("typed <%s>\n", lines.Text())
			if lines.Text() == "hello" {
				break
			}
		}
		return lines.Err()
	}
	return nil
}
