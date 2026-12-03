.PHONY: fmt vet test bench check build build-win build-all run-dev clean

fmt:
	gofmt -w .

vet:
	go vet ./...

test:
	go test -race -count=1 -v -cover ./...

bench:
	go test -bench=. -benchmem ./internal/service

check:
	@test -z "$$(gofmt -l .)" || (echo "Formatting issues detected:"; gofmt -l .; exit 1)
	go vet ./...
	go test -race -count=1 -v -cover ./...

build:
	go build -o quiz-app .

build-win:
	GOOS=windows GOARCH=amd64 go build -o quiz-app.exe .

build-all: build build-win

run-dev:
	go run . -mode=dev -addr=:8080

clean:
	rm -f quiz-app quiz-app.exe coverage.out
	rm -rf data
