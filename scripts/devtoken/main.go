package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kartik/financial-infrastructure/internal/auth"
	"github.com/kartik/financial-infrastructure/internal/config"
)

func main() {
	sub := flag.String("sub", uuid.NewString(), "subject user UUID")
	roles := flag.String("roles", "customer", "comma-separated roles (customer,merchant,reviewer,admin)")
	ttl := flag.Duration("ttl", 24*time.Hour, "token lifetime")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config: %v\n", err)
		os.Exit(1)
	}

	uid, err := uuid.Parse(*sub)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid sub uuid: %v\n", err)
		os.Exit(1)
	}

	roleList := strings.Split(*roles, ",")
	tok, err := auth.GenerateToken(cfg.JWTSecret, cfg.JWTIssuer, cfg.JWTAudience, uid, roleList, *ttl)
	if err != nil {
		fmt.Fprintf(os.Stderr, "generate token: %v\n", err)
		os.Exit(1)
	}

	fmt.Println(tok)
}
