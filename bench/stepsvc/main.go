// Command stepsvc is a small in-memory JSON cache. It exists to test load that
// changes while it is being recorded: its cache keeps growing until it is full.
package main

import (
	"container/list"
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"sync"
)

type item struct {
	Key  string            `json:"key"`
	Tags map[string]string `json:"tags"`
	Data []float64         `json:"data"`
}

func main() {
	addr := flag.String("addr", "127.0.0.1:9800", "listen address")
	size := flag.Int("items", 60000, "items kept")
	flag.Parse()
	var mu sync.Mutex
	order, byKey := list.New(), map[string]*list.Element{}
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.Path
		mu.Lock()
		e := byKey[key]
		if e == nil {
			it := &item{Key: key, Tags: map[string]string{"path": key, "host": r.Host}, Data: make([]float64, 256)}
			for i := range it.Data {
				it.Data[i] = float64(i) / 3
			}
			e = order.PushFront(it)
			byKey[key] = e
			if order.Len() > *size {
				old := order.Remove(order.Back()).(*item)
				delete(byKey, old.Key)
			}
		} else {
			order.MoveToFront(e)
		}
		it := e.Value.(*item)
		mu.Unlock()
		json.NewEncoder(w).Encode(it)
	})
	log.Fatal(http.ListenAndServe(*addr, nil))
}
