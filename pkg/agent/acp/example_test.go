package acp_test

import (
	"context"
	"fmt"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/acp"
	"github.com/sonnes/gopi/pkg/session"
)

// The example runs Gemini CLI as an ACP agent. It needs the gemini
// command and an account, so the test does not run it.
func ExampleDriver() {
	ctx := context.Background()
	d := acp.Driver(
		[]string{"gemini", "--acp"},
		acp.Auth("oauth-personal"),
	)
	r, err := d.Start(ctx, agent.Config{
		SessionID: "s1",
		Dir:       ".",
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	defer r.Close()

	msgs, err := r.Run(ctx, session.Text("List the files.")).Wait()
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(len(msgs) > 0)
}
