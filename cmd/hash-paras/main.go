package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/to-lose-letrec/nomos/internal/parse"
)

func main() {
	for _, path := range os.Args[1:] {
		src, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "read %s: %v\n", path, err)
			continue
		}
		chunks, err := parse.Paragraphs(path, src)
		if err != nil {
			fmt.Fprintf(os.Stderr, "parse %s: %v\n", path, err)
			continue
		}
		for _, c := range chunks {
			b, _ := json.Marshal(c)
			fmt.Println(string(b))
		}
	}
}
