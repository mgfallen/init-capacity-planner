// Command schema печатает DDL или smoke-INSERT для секции schema.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/mgfallen/init-capacity-planner/internal/config"
)

func main() {
	configPath := flag.String("config", "", "path to YAML specification with schema")
	ddl := flag.Bool("ddl", false, "print DDL instead of INSERT statements")
	rows := flag.Int("rows", 10, "max rows per table for INSERT output")
	flag.Parse()

	if *configPath == "" {
		fmt.Fprintln(os.Stderr, "usage: schema -config <spec.yaml> [-ddl] [-rows N]")
		os.Exit(2)
	}
	raw, err := config.LoadFromFile(*configPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	if raw.Schema == nil {
		log.Fatal("config has no schema section")
	}
	var statements []string
	if *ddl {
		statements, err = raw.Schema.DDL()
	} else {
		statements, err = raw.Schema.InsertSQL(1, *rows)
	}
	if err != nil {
		log.Fatalf("generate: %v", err)
	}
	fmt.Println(strings.Join(statements, ";\n") + ";")
}
