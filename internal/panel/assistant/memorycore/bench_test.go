//go:build !js

package memorycore

import (
	"context"
	"fmt"
	"testing"
	"time"

	quipuembed "github.com/limeflash/quipu-embed/go"
	"github.com/limeflash/quipu-embed/go/embedtest"
)

// BenchmarkRecall is the search an answer waits for, over a full memory (memoryRecallTime in the panel).
func BenchmarkRecall(b *testing.B) {
	for _, length := range []int{60, 400} {
		b.Run(fmt.Sprintf("200x%d", length), func(b *testing.B) {
			memory, err := quipuembed.New(quipuembed.Options{Wasm: Wasm, Store: embedtest.NewStore(), Model: embedtest.NewModel().Ask,
				Limits: quipuembed.Limits{Notes: 200, Text: 400, Block: 6000, Recall: time.Minute}})
			if err != nil {
				b.Fatal(err)
			}
			defer memory.Close()
			alice, err := memory.ForUser("alice")
			if err != nil {
				b.Fatal(err)
			}
			notes := make([]quipuembed.ImportNote, 200)
			for i := range notes {
				text := []rune(fmt.Sprintf("Нода de%d", i))
				for word := 0; len(text) < length; word++ {
					text = append(text, []rune(fmt.Sprintf(" слово%d", i*1000+word))...)
				}
				notes[i].Text = string(text[:length])
			}
			if _, err := alice.Notes.Import(context.Background(), notes, quipuembed.ImportOptions{}); err != nil {
				b.Fatal(err)
			}
			for b.Loop() {
				if got := alice.Recall(context.Background(), "Что у нас с нодой de7, слово7001?"); got.Err != nil || got.Block == "" {
					b.Fatalf("%+v", got)
				}
			}
		})
	}
}
