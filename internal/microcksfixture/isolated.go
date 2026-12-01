package microcksfixture

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime/multipart"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/network"
	"github.com/testcontainers/testcontainers-go/wait"
	client "microcks.io/go-client"
)

type Artifact struct {
	Name string
	Data []byte
	Main bool
}

// RunIsolated imports artifacts into a fresh Microcks instance on an internal
// bridge. The local Docker host can reach this bridge without publishing ports.
func RunIsolated(ctx context.Context, artifacts []Artifact, run func(*http.Client, string) error) (result error) {
	bridge, err := network.New(ctx, network.WithInternal())
	if err != nil {
		return fmt.Errorf("create internal Microcks network: %w", err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := bridge.Remove(cleanup); err != nil {
			result = errors.Join(result, fmt.Errorf("remove Microcks network: %w", err))
		}
	}()

	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:      Image,
			Networks:   []string{bridge.Name},
			WaitingFor: wait.ForLog("Started MicrocksApplication"),
		},
		Started: true,
	})
	if container != nil {
		defer func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := container.Terminate(cleanup); err != nil {
				result = errors.Join(result, fmt.Errorf("terminate Microcks: %w", err))
			}
		}()
	}
	if err != nil {
		return fmt.Errorf("start isolated Microcks: %w", err)
	}
	ip, err := container.ContainerIP(ctx)
	if err != nil || net.ParseIP(ip) == nil {
		return errors.New("isolated Microcks network address unavailable")
	}
	host := "http://" + net.JoinHostPort(ip, "8080")
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	httpClient := &http.Client{
		Transport: transport,
		Timeout:   20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	api, err := client.NewClient(host+"/api", client.WithHTTPClient(httpClient))
	if err != nil {
		return err
	}
	for _, artifact := range artifacts {
		if err := importArtifact(ctx, api, artifact); err != nil {
			return fmt.Errorf("import %s into Microcks: %w", artifact.Name, err)
		}
	}
	return run(httpClient, host)
}

func importArtifact(ctx context.Context, api *client.Client, artifact Artifact) error {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", artifact.Name)
	if err != nil {
		return err
	}
	if _, err := part.Write(artifact.Data); err != nil {
		return err
	}
	if err := form.WriteField("mainArtifact", strconv.FormatBool(artifact.Main)); err != nil {
		return err
	}
	if err := form.Close(); err != nil {
		return err
	}
	resp, err := api.UploadArtifactWithBody(ctx, nil, form.FormDataContentType(), &body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
