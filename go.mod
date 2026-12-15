module code.jeanavril.com/jean/steckwerk

go 1.27.5

tool (
	connectrpc.com/connect/v2/cmd/protoc-gen-connect-go
	google.golang.org/protobuf/cmd/protoc-gen-go
)

require (
	connectrpc.com/connect/v2 v2.2.0
	golang.org/x/sys v0.51.0
	golang.org/x/term v0.49.0
	google.golang.org/protobuf v1.36.12
)

require github.com/coder/websocket v1.8.15 // indirect
