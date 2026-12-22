package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const token = "dev-token"

type secret struct {
	value   string
	updated int64
}

type fakeCluster struct {
	mu      sync.Mutex
	file    *string
	history []map[string]any
	secrets map[string]map[string]secret
	tailnet map[string]int
	tokens  map[string]devToken
	clock   int64
}

func newFakeCluster() *fakeCluster {
	return &fakeCluster{secrets: map[string]map[string]secret{}, tailnet: map[string]int{}, tokens: map[string]devToken{}}
}

func (c *fakeCluster) view() map[string]any {
	for _, release := range c.history {
		if release["status"] == "deploying" {
			release["status"] = "done"
			break
		}
	}
	var services []map[string]any
	for service, own := range c.secrets {
		var names []map[string]any
		for name, s := range own {
			names = append(names, map[string]any{"name": name, "updated_at": s.updated})
		}
		services = append(services, map[string]any{"service": service, "own": names})
	}
	view := map[string]any{
		"file":    c.file,
		"source":  map[string]any{"kind": "upload"},
		"history": c.history,
		"vaults":  map[string]any{"services": services},
	}
	if c.file == nil {
		view["source"] = nil
	}
	return view
}

func (c *fakeCluster) tailnetView() map[string]any {
	var services []map[string]any
	for service, polls := range c.tailnet {
		named := map[string]any{"service": service, "state": "needs_login", "login_url": "https://login.tailscale.com/a/1"}
		if polls > 0 {
			named = map[string]any{"service": service, "state": "ready", "host": "lab-" + service + ".tail1.ts.net"}
		}
		c.tailnet[service] = polls + 1
		services = append(services, named)
	}
	return map[string]any{"services": services}
}

func (c *fakeCluster) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	reply := func(status int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	if r.Header.Get("Authorization") != "Bearer "+token {
		reply(http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}
	var body map[string]string
	_ = json.NewDecoder(r.Body).Decode(&body)
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/"), "/")
	route := r.Method + " " + r.URL.Path
	switch {
	case route == "POST /api/dev/deploy/plan":
		if strings.Contains(body["source"], "Web") {
			reply(http.StatusUnprocessableEntity, map[string]any{
				"error":    "invalid_deploy",
				"problems": []map[string]string{{"service": "Web", "message": "Use lowercase names."}},
			})
			return
		}
		reply(http.StatusOK, map[string]any{"plan": map[string]any{
			"steps": []map[string]string{{"kind": "install", "text": "Install web"}},
			"notes": []any{},
		}})
	case route == "PUT /api/dev/deploy":
		source := body["source"]
		c.file = &source
		c.clock++
		c.history = append([]map[string]any{{"id": fmt.Sprint(c.clock), "status": "deploying"}}, c.history...)
		reply(http.StatusOK, map[string]any{"history": c.history})
	case route == "GET /api/dev/deploy":
		reply(http.StatusOK, c.view())
	case len(parts) == 5 && parts[0] == "deploy" && parts[1] == "services" && parts[3] == "secrets":
		service, name := parts[2], parts[4]
		if r.Method == http.MethodDelete {
			delete(c.secrets[service], name)
			if len(c.secrets[service]) == 0 {
				delete(c.secrets, service)
			}
		} else {
			if c.secrets[service] == nil {
				c.secrets[service] = map[string]secret{}
			}
			c.clock++
			c.secrets[service][name] = secret{value: body["value"], updated: c.clock}
		}
		reply(http.StatusOK, c.view())
	case route == "POST /api/dev/tokens":
		c.clock++
		project := body["project"]
		made := devToken{ID: fmt.Sprint("t", c.clock), Name: body["name"], Project: &project}
		c.tokens[made.ID] = made
		reply(http.StatusCreated, map[string]any{"token": made, "secret": "innd_" + made.ID})
	case route == "GET /api/dev/tokens":
		tokens := []devToken{}
		for _, token := range c.tokens {
			tokens = append(tokens, token)
		}
		reply(http.StatusOK, tokens)
	case len(parts) == 3 && parts[0] == "dev" && parts[1] == "tokens" && r.Method == http.MethodDelete:
		if _, ok := c.tokens[parts[2]]; !ok {
			reply(http.StatusNotFound, map[string]string{"error": "not_found"})
			return
		}
		delete(c.tokens, parts[2])
		w.WriteHeader(http.StatusNoContent)
	case route == "GET /api/tailscale":
		reply(http.StatusOK, c.tailnetView())
	case len(parts) == 3 && parts[0] == "tailscale" && parts[1] == "services":
		if r.Method == http.MethodDelete {
			delete(c.tailnet, parts[2])
		} else if _, ok := c.tailnet[parts[2]]; !ok {
			c.tailnet[parts[2]] = 0
		}
		reply(http.StatusOK, c.tailnetView())
	case route == "GET /api/deploy/databases/main/logins/analyst":
		reply(http.StatusOK, map[string]any{
			"user": "analyst", "password": "pw", "database": "shop", "access": "read",
			"host": "lab-main.tail1.ts.net", "port": 5432,
			"url": "postgres://analyst:pw@lab-main.tail1.ts.net:5432/shop?sslmode=require",
		})
	default:
		reply(http.StatusNotFound, map[string]string{"error": "not_found"})
	}
}

func factories() map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"innos": providerserver.NewProtocol6WithError(New("test")()),
	}
}

func config(server, extra string) string {
	return fmt.Sprintf(`
provider "innos" {
  server = %q
  token  = %q
}

resource "innos_service_secret" "key" {
  service = "web"
  name    = "API_KEY"
  value   = "s3cret"
}

resource "innos_deployment" "main" {
  source = provider::innos::toml({
    services = {
      web = {
        image   = "ghcr.io/acme/web:1"
        port    = 8080
        copies  = 2
        secrets = ["API_KEY"]
        tls     = null
      }
    }
    databases = {
      main = { engine = "postgres", version = "18" }
    }
    projects = {
      shop = {}
    }
  })
  depends_on = [innos_service_secret.key]
}

resource "innos_tailnet_service" "web" {
  service    = "web"
  wait       = true
  depends_on = [innos_deployment.main]
}

resource "innos_project_token" "shop" {
  project    = "shop"
  name       = "shop CI"
  depends_on = [innos_deployment.main]
}

data "innos_database_login" "analyst" {
  database   = "main"
  login      = "analyst"
  depends_on = [innos_deployment.main]
}
%s
`, server, token, extra)
}

func TestProviderManagesACluster(t *testing.T) {
	pollEvery = 10 * time.Millisecond
	cluster := newFakeCluster()
	server := httptest.NewServer(cluster)
	defer server.Close()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(),
		Steps: []resource.TestStep{
			{
				Config: config(server.URL, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("innos_deployment.main", "status", "done"),
					resource.TestMatchResourceAttr("innos_deployment.main", "source", regexp.MustCompile(`(?s)\[services\.web\].*copies = 2.*port = 8080`)),
					resource.TestCheckResourceAttrSet("innos_service_secret.key", "updated_at"),
					resource.TestCheckResourceAttr("innos_tailnet_service.web", "state", "ready"),
					resource.TestCheckResourceAttr("innos_tailnet_service.web", "host", "lab-web.tail1.ts.net"),
					resource.TestCheckResourceAttr("data.innos_database_login.analyst", "database_name", "shop"),
					resource.TestCheckResourceAttr("data.innos_database_login.analyst", "port", "5432"),
					resource.TestMatchResourceAttr("innos_deployment.main", "source", regexp.MustCompile(`\[projects\.shop\]`)),
					resource.TestMatchResourceAttr("innos_project_token.shop", "token", regexp.MustCompile(`^innd_`)),
				),
			},
			{
				PreConfig: func() {
					cluster.mu.Lock()
					defer cluster.mu.Unlock()
					cluster.clock++
					cluster.secrets["web"]["API_KEY"] = secret{value: "changed", updated: cluster.clock}
					edited := *cluster.file + "\n[services.extra]\nimage = \"x\"\n"
					cluster.file = &edited
				},
				Config: config(server.URL, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("innos_service_secret.key", plancheck.ResourceActionUpdate),
						plancheck.ExpectResourceAction("innos_deployment.main", plancheck.ResourceActionUpdate),
					},
				},
				Check: func(_ *terraform.State) error {
					cluster.mu.Lock()
					defer cluster.mu.Unlock()
					if got := cluster.secrets["web"]["API_KEY"].value; got != "s3cret" {
						return fmt.Errorf("the secret wasn't set back: %q", got)
					}
					if strings.Contains(*cluster.file, "extra") {
						return fmt.Errorf("the edit made outside Terraform is still there")
					}
					return nil
				},
			},
			{
				Config:      strings.Replace(config(server.URL, ""), "web = {", "Web = {", 1),
				ExpectError: regexp.MustCompile(`The deploy file has a problem: Web`),
			},
		},
	})

	if len(cluster.tailnet) != 0 || len(cluster.secrets) != 0 || len(cluster.tokens) != 0 {
		t.Fatalf("destroy left things behind: %v %v %v", cluster.tailnet, cluster.secrets, cluster.tokens)
	}
	if cluster.file == nil || !strings.Contains(*cluster.file, "[services.web]") {
		t.Fatal("destroy removed the deployment without remove_on_destroy")
	}
}
