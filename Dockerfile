# --- build ---
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY internal ./internal
COPY web ./web
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /consultar-cpf .

# --- runtime ---
FROM alpine:3
RUN apk add --no-cache ca-certificates && adduser -D -u 10001 app \
 && mkdir /data && chown app /data
COPY --from=build /consultar-cpf /usr/local/bin/consultar-cpf
USER app
ENV PORT=8080 WORKSPACES_FILE=/data/workspaces.json
EXPOSE 8080
ENTRYPOINT ["consultar-cpf"]
