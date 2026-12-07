package agent

import (
	"context"
	"fmt"
	"log"
	"time"

	"probex/internal/protocol"
)

func awaitApproval(ctx context.Context, c *Config, hostInfo protocol.Info, dial nativeDial) error {
	info := c.helloInfo(ctx, hostInfo)
	setup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, err := dial(setup, protocol.NativeHello{Purpose: "register", RegistrationID: c.registrationID, Info: &info})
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
		if reply.Type != "registration" {
			return &permanentError{fmt.Errorf("invalid registration reply")}
		}
		switch reply.Admission {
		case "approved":
			if !validToken(reply.Token) {
				return &permanentError{fmt.Errorf("approved registration has no valid node token")}
			}
			if err := c.saveToken(reply.Token); err != nil {
				return &permanentError{fmt.Errorf("save registration in %s: %w", c.ConfigPath, err)}
			}
			c.Token, c.registrationID, c.registrationConfig = reply.Token, "", nil
			return nil
		case "review":
			cancel()
			log.Print("registration submitted; awaiting approval")
			readCtx = ctx
		default:
			return &permanentError{fmt.Errorf("registration %s; request a new token from the administrator", reply.Admission)}
		}
	}
}
