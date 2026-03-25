    .PHONY: deps build run clean

    deps:
		go mod tidy
		go mod download

    build:
		go build -o bin/flyimg ./cmd/flyimg

    run:
		sudo -E ./bin/flyimg -s3 s3://flyio-platform-hiring-challenge/images -db /var/lib/flyimg/state.db

    clean:
		rm -rf bin
