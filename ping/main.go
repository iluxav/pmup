// Command ping is a minimal test server for playing with pmup's load
// balancing: GET /ping reports which instance answered.
//
//	pmup up ping --port 8080 --dir ./ping -- go run .
//	pmup scale ping 4
//	curl localhost:8080/ping   # {"instance":"0"} .. {"instance":"3"}
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
)

func main() {
	id := os.Getenv("PMUP_INSTANCE")
	if id == "" {
		id = fmt.Sprintf("pid-%d", os.Getpid())
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	http.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		fmt.Printf("instance %s\n", id)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"instance": id})
	})

	log.Printf("ping: instance %s listening on 127.0.0.1:%s", id, port)
	log.Fatal(http.ListenAndServe("127.0.0.1:"+port, nil))
}
