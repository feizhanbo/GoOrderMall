package main

import (
	"ordersys/internal/bootstrap"
	"os"
)

func main() { os.Exit(bootstrap.Main("worker", os.Args[1:], os.Stdout)) }
