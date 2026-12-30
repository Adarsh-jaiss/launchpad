FROM node:22-alpine AS styles
WORKDIR /src
RUN npm install --no-audit --no-fund --save-exact tailwindcss@4.3.3 @tailwindcss/cli@4.3.3
COPY web ./web
RUN ./node_modules/.bin/tailwindcss -i web/static/css/input.css -o web/static/css/app.css --minify

FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY cloudflare ./cloudflare
COPY web ./web
COPY --from=styles /src/web/static/css/app.css ./web/static/css/app.css
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -trimpath -o /launchpad ./cmd/dispatch

FROM build AS export
RUN mkdir /offline && LAUNCHPAD_PREVIEW_FILE=/offline/index.html go test -count=1 -run TestOfflinePreview ./cmd/dispatch

FROM nginxinc/nginx-unprivileged:stable-alpine AS preview
COPY --from=export /offline/ /usr/share/nginx/html/
EXPOSE 8080

FROM gcr.io/distroless/static-debian12:nonroot AS live
COPY --from=build /launchpad /launchpad
EXPOSE 8080
ENTRYPOINT ["/launchpad"]
