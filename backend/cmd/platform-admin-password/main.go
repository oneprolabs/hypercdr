// platform-admin-password is the offline recovery command for the built-in administrator.
package main

import (
	"bufio"
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"golang.org/x/crypto/bcrypt"
)

func main() {
	username := flag.String("user", "admin@hypercdr.com", "administrator login username")
	flag.Parse()
	databaseURL := strings.TrimSpace(os.Getenv("HCDR_DATABASE_URL"))
	if databaseURL == "" {
		fatal("HCDR_DATABASE_URL is required")
	}
	reader := bufio.NewReader(os.Stdin)
	password, confirmation, err := readPasswords(reader)
	if err != nil {
		fatal("could not read passwords securely")
	}
	if len(password) < 8 || len(password) > 72 {
		fatal("password must be 8–72 bytes")
	}
	if password != confirmation {
		fatal("passwords do not match")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		fatal(err.Error())
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		fatal(err.Error())
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := reset(ctx, db, *username, hash); err != nil {
		fatal(err.Error())
	}
	fmt.Fprintln(os.Stdout, "Administrator password updated.")
}

func reset(ctx context.Context, db *sql.DB, username string, hash []byte) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("could not connect to the platform database")
	}
	defer tx.Rollback()
	var id string
	err = tx.QueryRowContext(ctx, `update users set password_hash=$1, must_change_password=false, updated_at=now()
		where lower(username)=lower($2) and is_system_admin returning id`, string(hash), username).Scan(&id)
	if err == sql.ErrNoRows {
		return fmt.Errorf("administrator account was not found")
	}
	if err != nil {
		return fmt.Errorf("could not update administrator password")
	}
	for _, query := range []string{
		"delete from platform_sessions where user_id=$1",
		"delete from password_reset_tokens where user_id=$1",
	} {
		if _, err := tx.ExecContext(ctx, query, id); err != nil {
			return fmt.Errorf("could not revoke existing administrator credentials")
		}
	}
	return tx.Commit()
}

func readPasswords(reader *bufio.Reader) (string, string, error) {
	info, err := os.Stdin.Stat()
	if err != nil {
		return "", "", err
	}
	if info.Mode()&os.ModeCharDevice != 0 {
		mode := exec.Command("stty", "-g")
		mode.Stdin = os.Stdin
		previous, err := mode.Output()
		if err != nil {
			return "", "", err
		}
		setMode := func(value string) error {
			cmd := exec.Command("stty", value)
			cmd.Stdin = os.Stdin
			return cmd.Run()
		}
		if err := setMode("-echo"); err != nil {
			return "", "", err
		}
		defer setMode(strings.TrimSpace(string(previous)))
	}
	fmt.Fprint(os.Stderr, "New administrator password: ")
	password, err := reader.ReadString('\n')
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", "", err
	}
	fmt.Fprint(os.Stderr, "Confirm password: ")
	confirmation, err := reader.ReadString('\n')
	fmt.Fprintln(os.Stderr)
	return strings.TrimSuffix(password, "\n"), strings.TrimSuffix(confirmation, "\n"), err
}

func fatal(message string) { fmt.Fprintln(os.Stderr, message); os.Exit(1) }
