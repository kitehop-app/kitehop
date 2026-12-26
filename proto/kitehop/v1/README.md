# Go bindings

From the repository root, with `protoc` (36.1) installed:

```sh
go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.10
PATH="$(go env GOPATH)/bin:$PATH" protoc --go_out=. --go_opt=paths=source_relative proto/kitehop/v1/kitehop_v1.proto
```
