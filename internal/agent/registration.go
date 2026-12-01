package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"probex/internal/protocol"
)

func awaitApproval(ctx context.Context, c Config, id *identity, dial nativeDial) error {
	info := Collect(ctx)
	setup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, err := dial(setup, protocol.NativeHello{Purpose: "register", NodeID: id.ID, Name: c.Name, Key: id.Key, Info: &info})
	if err != nil {
		return err
	}
	conn := protocol.NewNativeSession(raw)
	defer conn.Close()
	readCtx := setup
	for {
		var reply protocol.Message
		if err := conn.ReadJSON(readCtx, &reply); err != nil {
			return err
		}
		if reply.Type == "error" {
			return nativeFailure(reply)
		}
		if reply.Type != "registration" || !protocol.ValidNodeID(reply.ID) || (id.ID != "" && id.ID != reply.ID) {
			return &permanentError{fmt.Errorf("invalid server registration reply")}
		}
		if reply.Admission != "review" && reply.Admission != "approved" {
			return &permanentError{fmt.Errorf("registration %s; use --rejoin or a new join key to request admission again", reply.Admission)}
		}
		next := *id
		next.ID, next.Enrolled = reply.ID, reply.Admission == "approved"
		if next != *id {
			if err := saveIdentity(c.State, next); err != nil {
				return &permanentError{fmt.Errorf("save registration identity %s: %w", c.State, err)}
			}
			*id = next
		}
		if id.Enrolled {
			return nil
		}
		cancel()
		log.Printf("registration submitted for %s (%s); awaiting approval", c.Name, id.ID)
		readCtx = ctx
	}
}

func saveIdentity(path string, id identity) (err error) {
	data, err := json.Marshal(id)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".probex-identity-*")
	if err != nil {
		return err
	}
	name := file.Name()
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(name))
		}
	}()
	_, writeErr := file.Write(data)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(name, path)
}
