// Package aws reads the public AWS Health Dashboard. One service is one
// region (or the global set of services): its components are the service
// catalog rows for that selection, and its incidents are the active events
// that name the region or the global catalog.
package aws

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"golang.org/x/sync/singleflight"

	"downradar.info/backend/internal/adapters"
)

const KindAWS = "aws"

const (
	defaultCurrentEventsURL = "https://health.aws.amazon.com/public/currentevents"
	defaultServicesURL      = "https://servicedata-ap-northeast-1-prod.s3.amazonaws.com/services.json"
	defaultHistoryURL       = "https://history-events-ap-northeast-1-prod.s3.amazonaws.com/historyevents.json"
	defaultCacheTTL         = 90 * time.Second
	catalogCacheTTL         = 15 * time.Minute
	historyCacheTTL         = 15 * time.Minute
	incidentPage            = "https://status.aws.amazon.com/"
)

// Status codes in the dashboard's impacted_services map: 0 is normal, 1 is
// degraded, 2 is a partial disruption and 3 is a major disruption.
var awsStatusHealth = map[string]adapters.Health{
	"0": adapters.HealthOK,
	"1": adapters.HealthDegraded,
	"2": adapters.HealthPartial,
	"3": adapters.HealthMajor,
}

// serviceGroups keeps the dashboard's service names in a small, stable set of
// component groups. The public catalog carries no category, so unknown future
// names fall back to Other rather than failing a poll.
var serviceGroups = map[string]string{
	"AWS Abuse Signal API":               "Security",
	"AWS Account Management":             "Management",
	"AWS Activate Console":               "Management",
	"AWS Agent Registry":                 "AI/ML",
	"AWS Amplify":                        "Developer Tools",
	"AWS Amplify Admin":                  "Developer Tools",
	"AWS Amplify Gen 3":                  "Developer Tools",
	"AWS App Mesh":                       "Networking",
	"AWS App Monetization":               "Management",
	"AWS App Runner":                     "Compute",
	"AWS App Studio":                     "Developer Tools",
	"AWS AppConfig":                      "Developer Tools",
	"AWS AppFabric":                      "Integration",
	"AWS AppSync":                        "Integration",
	"AWS Application Discovery Service":  "Compute",
	"AWS Application Migration Service":  "Compute",
	"AWS Artifact":                       "Security",
	"AWS Assurance":                      "Security",
	"AWS Audit Manager":                  "Security",
	"AWS B2B Data Interchange":           "Integration",
	"AWS Backup":                         "Storage",
	"AWS Batch":                          "Compute",
	"AWS Billing Console":                "Management",
	"AWS Certificate Manager":            "Security",
	"AWS Chatbot":                        "Integration",
	"AWS Clean Rooms":                    "Analytics",
	"AWS Client VPN":                     "Networking",
	"AWS Cloud Map":                      "Networking",
	"AWS Cloud WAN":                      "Networking",
	"AWS Cloud9":                         "Developer Tools",
	"AWS CloudFormation":                 "Management",
	"AWS CloudHSM":                       "Security",
	"AWS CloudShell":                     "Developer Tools",
	"AWS CloudTrail":                     "Security",
	"AWS CodeArtifact":                   "Developer Tools",
	"AWS CodeBuild":                      "Developer Tools",
	"AWS CodeCommit":                     "Developer Tools",
	"AWS CodeDeploy":                     "Developer Tools",
	"AWS CodePipeline":                   "Developer Tools",
	"AWS Compute Optimizer":              "Compute",
	"AWS Config":                         "Management",
	"AWS Console Mobile App":             "Management",
	"AWS Context":                        "Management",
	"AWS Control Tower":                  "Management",
	"AWS Data Exchange":                  "Storage",
	"AWS Data Pipeline":                  "Analytics",
	"AWS DataSync":                       "Compute",
	"AWS Database Migration Service":     "Database",
	"AWS Deadline Cloud":                 "Compute",
	"AWS DevOps Agent":                   "Developer Tools",
	"AWS Device Farm":                    "Developer Tools",
	"AWS Direct Connect":                 "Networking",
	"AWS Directory Service":              "Security",
	"AWS Elastic Beanstalk":              "Compute",
	"AWS Elastic Disaster Recovery":      "Compute",
	"AWS Elastic VMWare Service":         "Compute",
	"AWS Elemental":                      "Media",
	"AWS End User Messaging":             "Integration",
	"AWS Entity Resolution":              "Analytics",
	"AWS Fargate":                        "Compute",
	"AWS Fault Injection Service":        "Management",
	"AWS Firewall Manager":               "Networking",
	"AWS Global Accelerator":             "Networking",
	"AWS Glue":                           "Analytics",
	"AWS Glue DataBrew":                  "Analytics",
	"AWS Ground Station":                 "Networking",
	"AWS Health":                         "Management",
	"AWS HealthImaging":                  "Storage",
	"AWS HealthLake":                     "Analytics",
	"AWS HealthOmics":                    "Analytics",
	"AWS IAM Identity Center":            "Security",
	"AWS Identity and Access Management": "Security",
	"AWS Identity and Access Management Roles Anywhere": "Security",
	"AWS Import/Export":                               "Compute",
	"AWS Internet Connectivity":                       "Networking",
	"AWS IoT Core":                                    "IoT",
	"AWS IoT Device Defender":                         "IoT",
	"AWS IoT Device Management":                       "IoT",
	"AWS IoT FleetWise":                               "IoT",
	"AWS IoT Greengrass":                              "IoT",
	"AWS IoT SiteWise":                                "IoT",
	"AWS IoT TwinMaker":                               "IoT",
	"AWS Key Management Service":                      "Security",
	"AWS Lake Formation":                              "Analytics",
	"AWS Lambda":                                      "Compute",
	"AWS Launch Wizard":                               "Compute",
	"AWS License Manager":                             "Management",
	"AWS MCP Server":                                  "AI/ML",
	"AWS Mainframe Modernization":                     "Compute",
	"AWS Management Console":                          "Management",
	"AWS Marketplace":                                 "Management",
	"AWS Migration Hub":                               "Compute",
	"AWS Migration Hub Journeys":                      "Compute",
	"AWS Migration Hub Orchestrator":                  "Compute",
	"AWS Migration Hub Strategy Recommendations":      "Compute",
	"AWS NAT Gateway":                                 "Networking",
	"AWS Network Firewall":                            "Networking",
	"AWS Organizations":                               "Management",
	"AWS Outposts":                                    "Compute",
	"AWS Parallel Computing Service":                  "Compute",
	"AWS Partner Central":                             "Management",
	"AWS Payment Cryptography":                        "Security",
	"AWS Price List Service":                          "Management",
	"AWS Private CA Connector for Active Directory":   "Security",
	"AWS Private CA Connector for SCEP":               "Security",
	"AWS Private Certificate Authority":               "Security",
	"AWS Proton":                                      "Compute",
	"AWS Quick":                                       "Analytics",
	"AWS RTB Fabric":                                  "Networking",
	"AWS Resilience Hub":                              "Management",
	"AWS Resource Access Manager":                     "Security",
	"AWS Resource Explorer":                           "Management",
	"AWS Resource Groups":                             "Management",
	"AWS Resource Groups Tagging API":                 "Management",
	"AWS Secrets Manager":                             "Security",
	"AWS Security Agent":                              "Security",
	"AWS Security Hub":                                "Security",
	"AWS Security Incident Response":                  "Security",
	"AWS Security Token Service":                      "Security",
	"AWS Serverless Application Repository":           "Compute",
	"AWS Service Catalog":                             "Management",
	"AWS Service Quotas":                              "Management",
	"AWS Sign Up":                                     "Management",
	"AWS Sign-In":                                     "Security",
	"AWS Site-to-Site VPN":                            "Networking",
	"AWS Step Functions":                              "Integration",
	"AWS Storage Gateway":                             "Storage",
	"AWS Support API":                                 "Management",
	"AWS Support Center":                              "Management",
	"AWS Sustainability":                              "Management",
	"AWS Systems Manager":                             "Management",
	"AWS Systems Manager for SAP":                     "Management",
	"AWS Transfer Family":                             "Compute",
	"AWS Transform":                                   "Management",
	"AWS Transit Gateway":                             "Networking",
	"AWS Trusted Advisor":                             "Management",
	"AWS User Notifications":                          "Management",
	"AWS VPCE PrivateLink":                            "Networking",
	"AWS Verified Access":                             "Networking",
	"AWS WAF":                                         "Security",
	"AWS Well-Architected Tool":                       "Management",
	"AWS Wickr":                                       "Security",
	"AWS X-Ray":                                       "Developer Tools",
	"AWS re:Post Private":                             "Management",
	"Amazon API Gateway":                              "Integration",
	"Amazon AppFlow":                                  "Integration",
	"Amazon Athena":                                   "Analytics",
	"Amazon Augmented AI":                             "AI/ML",
	"Amazon Aurora DSQL Service":                      "Database",
	"Amazon Bedrock":                                  "AI/ML",
	"Amazon Braket":                                   "AI/ML",
	"Amazon Chime":                                    "Media",
	"Amazon Cloud Directory":                          "Security",
	"Amazon CloudFront":                               "Networking",
	"Amazon CloudSearch":                              "Database",
	"Amazon CloudWatch":                               "Management",
	"Amazon CloudWatch Application Insights":          "Management",
	"Amazon CloudWatch Evidently":                     "Management",
	"Amazon CloudWatch Internet Monitor":              "Management",
	"Amazon CloudWatch RUM":                           "Management",
	"Amazon CloudWatch Synthetics":                    "Management",
	"Amazon CodeCatalyst":                             "Developer Tools",
	"Amazon CodeGuru Profiler":                        "AI/ML",
	"Amazon CodeGuru Reviewer":                        "AI/ML",
	"Amazon Cognito":                                  "Security",
	"Amazon Comprehend":                               "AI/ML",
	"Amazon Comprehend Medical":                       "AI/ML",
	"Amazon Connect":                                  "Integration",
	"Amazon Connect Health":                           "AI/ML",
	"Amazon Data Firehose":                            "Analytics",
	"Amazon Data Lifecycle Manager":                   "Storage",
	"Amazon DataZone":                                 "Analytics",
	"Amazon Detective":                                "Security",
	"Amazon DevOps Guru":                              "AI/ML",
	"Amazon DocumentDB":                               "Database",
	"Amazon DynamoDB":                                 "Database",
	"Amazon EC2 Instance Connect":                     "Compute",
	"Amazon EMR Serverless":                           "Analytics",
	"Amazon ElastiCache":                              "Database",
	"Amazon Elastic Compute Cloud":                    "Compute",
	"Amazon Elastic Container Registry":               "Compute",
	"Amazon Elastic Container Registry Public":        "Compute",
	"Amazon Elastic Container Service":                "Compute",
	"Amazon Elastic File System":                      "Storage",
	"Amazon Elastic Kubernetes Service":               "Compute",
	"Amazon Elastic Load Balancing":                   "Networking",
	"Amazon Elastic MapReduce":                        "Analytics",
	"Amazon EventBridge":                              "Integration",
	"Amazon EventBridge Scheduler":                    "Integration",
	"Amazon FSx":                                      "Storage",
	"Amazon FinSpace":                                 "Analytics",
	"Amazon Forecast":                                 "AI/ML",
	"Amazon Fraud Detector":                           "Security",
	"Amazon FreeRTOS":                                 "IoT",
	"Amazon GameLift Servers":                         "Compute",
	"Amazon GameLift Streams":                         "Media",
	"Amazon Glacier":                                  "Storage",
	"Amazon GuardDuty":                                "Security",
	"Amazon Inspector":                                "Security",
	"Amazon Interactive Video Service":                "Media",
	"Amazon Kendra":                                   "AI/ML",
	"Amazon Kendra Intelligent Ranking":               "AI/ML",
	"Amazon Keyspaces":                                "Database",
	"Amazon Kinesis Data Streams":                     "Analytics",
	"Amazon Kinesis Video Streams":                    "Analytics",
	"Amazon Lex":                                      "AI/ML",
	"Amazon Lightsail":                                "Compute",
	"Amazon Location Service":                         "Integration",
	"Amazon MQ":                                       "Integration",
	"Amazon Machine Learning":                         "AI/ML",
	"Amazon Macie":                                    "Security",
	"Amazon Managed Blockchain":                       "Database",
	"Amazon Managed Grafana":                          "Analytics",
	"Amazon Managed Service for Apache Flink":         "Analytics",
	"Amazon Managed Service for Prometheus":           "Analytics",
	"Amazon Managed Streaming for Apache Kafka":       "Analytics",
	"Amazon Managed Workflows for Apache Airflow":     "Analytics",
	"Amazon MemoryDB for Redis":                       "Database",
	"Amazon Monitron":                                 "IoT",
	"Amazon Neptune":                                  "Database",
	"Amazon OpenSearch Service":                       "Database",
	"Amazon Personalize":                              "AI/ML",
	"Amazon Pinpoint":                                 "Integration",
	"Amazon Polly":                                    "AI/ML",
	"Amazon Q Apps":                                   "AI/ML",
	"Amazon Q Business":                               "AI/ML",
	"Amazon Redshift":                                 "Database",
	"Amazon Rekognition":                              "AI/ML",
	"Amazon Relational Database Service":              "Database",
	"Amazon Route 53":                                 "Networking",
	"Amazon Route 53 Application Recovery Controller": "Networking",
	"Amazon Route 53 Domain Registration":             "Networking",
	"Amazon Route 53 Global Resolver":                 "Networking",
	"Amazon Route 53 Private DNS":                     "Networking",
	"Amazon Route 53 Resolver":                        "Networking",
	"Amazon S3 Replication Time Control":              "Storage",
	"Amazon SageMaker":                                "AI/ML",
	"Amazon Security Lake":                            "Security",
	"Amazon Simple Email Service":                     "Integration",
	"Amazon Simple Notification Service":              "Integration",
	"Amazon Simple Queue Service":                     "Integration",
	"Amazon Simple Storage Service":                   "Storage",
	"Amazon Simple Workflow Service":                  "Integration",
	"Amazon SimpleDB":                                 "Database",
	"Amazon Textract":                                 "AI/ML",
	"Amazon Timestream":                               "Database",
	"Amazon Transcribe":                               "AI/ML",
	"Amazon Translate":                                "AI/ML",
	"Amazon VPC IP Address Manager":                   "Networking",
	"Amazon VPC Lattice":                              "Networking",
	"Amazon Verified Permissions":                     "Security",
	"Amazon Virtual Private Cloud":                    "Networking",
	"Amazon WorkMail":                                 "End User Computing",
	"Amazon WorkSpaces":                               "End User Computing",
	"Amazon WorkSpaces Applications":                  "End User Computing",
	"Amazon WorkSpaces Secure Browser":                "End User Computing",
	"Amazon WorkSpaces Thin Client":                   "End User Computing",
	"Auto Scaling":                                    "Compute",
	"Bedrock AgentCore":                               "AI/ML",
	"Control Catalog":                                 "Security",
	"EC2 Image Builder":                               "Compute",
	"EC2 Serial Console":                              "Compute",
	"Infrastructure Performance":                      "Management",
	"Kiro":                                            "Developer Tools",
	"Multiple services":                               "Other",
	"Network Access Analyzer":                         "Networking",
	"Reachability Analyzer":                           "Networking",
	"SageMaker Unified Studio":                        "AI/ML",
	"Traffic Mirroring":                               "Networking",
	"VM Import/Export":                                "Compute",
}

type AWS struct {
	client      *http.Client
	url         string
	servicesURL string
	historyURL  string
	ttl         time.Duration
	catalogTTL  time.Duration
	historyTTL  time.Duration
	now         func() time.Time
	mu          sync.Mutex
	cache       map[string]cachedResponse
	group       singleflight.Group
}

type cachedResponse struct {
	body      []byte
	status    int
	expiresAt time.Time
}

type fetchResult struct {
	body   []byte
	status int
}

type fetchError struct {
	err        error
	status     int
	retryAfter time.Duration
}

func (e *fetchError) Error() string { return e.err.Error() }
func (e *fetchError) Unwrap() error { return e.err }

func NewAWS(client *http.Client) *AWS {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return newAWS(client, defaultCacheTTL, catalogCacheTTL, historyCacheTTL, time.Now)
}

func newAWS(client *http.Client, ttl, catalogTTL, historyTTL time.Duration, now func() time.Time) *AWS {
	if client == nil {
		client = adapters.DefaultClient()
	}
	if now == nil {
		now = time.Now
	}
	return &AWS{
		client:      client,
		url:         defaultCurrentEventsURL,
		servicesURL: defaultServicesURL,
		historyURL:  defaultHistoryURL,
		ttl:         ttl,
		catalogTTL:  catalogTTL,
		historyTTL:  historyTTL,
		now:         now,
		cache:       map[string]cachedResponse{},
	}
}

func (a *AWS) Kind() string { return KindAWS }

type awsServiceRow struct {
	Service     string `json:"service"`
	ServiceName string `json:"service_name"`
	RegionID    string `json:"region_id"`
	RegionName  string `json:"region_name"`
}

type awsEventLogEntry struct {
	Summary   string `json:"summary"`
	Message   string `json:"message"`
	Status    any    `json:"status"`
	Timestamp int64  `json:"timestamp"`
}

type awsEvent struct {
	Date             string             `json:"date"`
	ARN              string             `json:"arn"`
	RegionName       string             `json:"region_name"`
	Status           string             `json:"status"`
	Service          string             `json:"service"`
	ServiceName      string             `json:"service_name"`
	Summary          string             `json:"summary"`
	EventLog         []awsEventLogEntry `json:"event_log"`
	ImpactedServices map[string]struct {
		ServiceName string `json:"service_name"`
		Current     string `json:"current"`
		Max         string `json:"max"`
	} `json:"impacted_services"`
}

func (a *AWS) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	selection, err := selectionFor(t)
	if err != nil {
		return adapters.Report{}, err
	}

	servicesURL := a.servicesURL
	if servicesURL == "" {
		servicesURL = defaultServicesURL
	}
	servicesOutcome, err := a.getCached(ctx, servicesURL, "application/json", a.catalogTTL, 8<<20)
	if err != nil {
		return a.reportError(err), err
	}
	var rows []awsServiceRow
	if err := json.Unmarshal(servicesOutcome.body, &rows); err != nil {
		return adapters.Report{HTTPStatus: servicesOutcome.status, Raw: servicesOutcome.body},
			fmt.Errorf("aws: decode services catalog: %w", err)
	}

	components, globalKeys, regionNames, ok := catalogComponents(rows, selection)
	if !ok {
		return adapters.Report{HTTPStatus: servicesOutcome.status, Raw: servicesOutcome.body},
			fmt.Errorf("aws: endpoint %q is not in the service catalog", selection)
	}

	currentURL := a.url
	if currentURL == "" {
		currentURL = defaultCurrentEventsURL
	}
	currentOutcome, err := a.getCached(ctx, currentURL, "application/json", a.ttl, 8<<20)
	if err != nil {
		return a.reportError(err), err
	}
	currentBody, err := decodeUTF16(currentOutcome.body)
	if err != nil {
		return adapters.Report{HTTPStatus: currentOutcome.status, Raw: currentOutcome.body}, err
	}
	var events []awsEvent
	if err := json.Unmarshal(currentBody, &events); err != nil {
		return adapters.Report{HTTPStatus: currentOutcome.status, Raw: currentBody},
			fmt.Errorf("aws: decode current events: %w", err)
	}

	statuses := activeStatuses(events)
	rep := adapters.Report{
		PageID:            "status.aws.amazon.com/" + selection,
		FetchedAt:         a.now().UTC(),
		HTTPStatus:        currentOutcome.status,
		Raw:               currentBody,
		ReplaceComponents: true,
	}
	allStatuses := make([]adapters.Health, 0, len(components))
	for i := range components {
		component := components[i]
		component.Status = adapters.HealthOK
		if health, ok := statuses[component.SourceID]; ok {
			component.Status = health
		}
		allStatuses = append(allStatuses, component.Status)
		rep.Components = append(rep.Components, component)
	}
	rep.Global = adapters.Worst(allStatuses...)

	rep.Incidents = activeIncidents(events, selection, globalKeys, regionNames)

	historyURL := a.historyURL
	if historyURL == "" {
		historyURL = defaultHistoryURL
	}
	if history, historyErr := a.getCached(ctx, historyURL, "application/json", a.historyTTL, 8<<20); historyErr == nil {
		if body, decodeErr := gunzipIfNeeded(history.body); decodeErr == nil {
			var byKey map[string][]awsHistoryEvent
			if jsonErr := json.Unmarshal(body, &byKey); jsonErr == nil {
				seen := make(map[string]bool, len(rep.Incidents))
				for _, inc := range rep.Incidents {
					seen[inc.SourceID] = true
				}
				rep.Incidents = append(rep.Incidents, resolvedIncidents(byKey, selection, globalKeys, regionNames, seen)...)
			}
		}
	}

	return rep, nil
}

func (a *AWS) reportError(err error) adapters.Report {
	var fe *fetchError
	if errors.As(err, &fe) {
		return adapters.Report{HTTPStatus: fe.status, RetryAfter: fe.retryAfter}
	}
	return adapters.Report{}
}

// selectionFor reads the region id or "global" from the target endpoint. A
// region query parameter on the URL is accepted as a fallback so older targets
// keep working without an endpoint.
func selectionFor(t adapters.Target) (string, error) {
	selection := strings.TrimSpace(t.Endpoint)
	if selection == "" {
		if parsed, err := url.Parse(strings.TrimSpace(t.URL)); err == nil {
			selection = strings.TrimSpace(parsed.Query().Get("region"))
		}
	}
	if selection == "" {
		return "", fmt.Errorf("aws: target %q names no region; set endpoint to a region id or global", t.URL)
	}
	return selection, nil
}

func catalogComponents(rows []awsServiceRow, selection string) ([]adapters.ComponentStatus, map[string]bool, map[string]string, bool) {
	global := strings.EqualFold(selection, "global")
	found := false
	seenNames := map[string]int{}
	duplicateNames := map[string]bool{}
	for _, row := range rows {
		region := strings.TrimSpace(row.RegionID)
		if global {
			if region != "" {
				continue
			}
		} else if region != selection {
			continue
		}
		found = true
		name := strings.TrimSpace(row.ServiceName)
		seenNames[name]++
		if seenNames[name] > 1 {
			duplicateNames[name] = true
		}
	}
	if !found {
		return nil, nil, nil, false
	}
	globalKeys := map[string]bool{}
	regionNames := map[string]string{}
	for _, row := range rows {
		region := strings.TrimSpace(row.RegionID)
		if region == "" {
			globalKeys[strings.TrimSpace(row.Service)] = true
			continue
		}
		if name := strings.TrimSpace(row.RegionName); name != "" {
			regionNames[region] = name
		}
	}
	components := make([]adapters.ComponentStatus, 0, len(rows))
	position := 0
	for _, row := range rows {
		region := strings.TrimSpace(row.RegionID)
		if global {
			if region != "" {
				continue
			}
		} else if region != selection {
			continue
		}
		position++
		name := strings.TrimSpace(row.ServiceName)
		sourceID := strings.TrimSpace(row.Service)
		if sourceID == "" || duplicateNames[name] {
			sourceID = name
		}
		components = append(components, adapters.ComponentStatus{
			SourceID: sourceID,
			Name:     name,
			Group:    serviceGroup(name),
			Position: position,
		})
	}
	return components, globalKeys, regionNames, true
}

func serviceGroup(name string) string {
	if group, ok := serviceGroups[name]; ok {
		return group
	}
	return "Other"
}

func activeStatuses(events []awsEvent) map[string]adapters.Health {
	out := map[string]adapters.Health{}
	for _, event := range events {
		for key, impact := range event.ImpactedServices {
			health := statusHealth(impact.Current)
			if current, ok := out[key]; ok && current.Severity() >= health.Severity() {
				continue
			}
			out[key] = health
		}
	}
	return out
}

func statusHealth(code string) adapters.Health {
	if health, ok := awsStatusHealth[strings.TrimSpace(code)]; ok {
		return health
	}
	return adapters.HealthUnknown
}

func activeIncidents(events []awsEvent, selection string, globalKeys map[string]bool, regionNames map[string]string) []adapters.Incident {
	var out []adapters.Incident
	global := strings.EqualFold(selection, "global")
	for _, event := range events {
		if event.ARN == "" {
			continue
		}
		if !eventMatches(event, selection, global, globalKeys) {
			continue
		}
		out = append(out, eventIncident(event, "active", regionNames))
	}
	return out
}

type awsHistoryEvent struct {
	Summary  string             `json:"summary"`
	ARN      string             `json:"arn"`
	Status   string             `json:"status"`
	Date     string             `json:"date"`
	EventLog []awsEventLogEntry `json:"event_log"`
}

func resolvedIncidents(byKey map[string][]awsHistoryEvent, selection string, globalKeys map[string]bool, regionNames map[string]string, seen map[string]bool) []adapters.Incident {
	global := strings.EqualFold(selection, "global")
	var out []adapters.Incident
	for _, events := range byKey {
		for _, event := range events {
			if event.ARN == "" || seen[event.ARN] {
				continue
			}
			resolvedAt := resolvedTime(event)
			if resolvedAt.IsZero() && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(event.Summary)), "[resolved]") {
				continue
			}
			converted := awsEvent{
				Date:        event.Date,
				ARN:         event.ARN,
				Status:      event.Status,
				ServiceName: event.Summary,
				Summary:     event.Summary,
				EventLog:    event.EventLog,
			}
			if !eventMatches(converted, selection, global, globalKeys) {
				continue
			}
			seen[event.ARN] = true
			incident := eventIncident(converted, "resolved", regionNames)
			if !resolvedAt.IsZero() {
				incident.ResolvedAt = &resolvedAt
			}
			out = append(out, incident)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].SourceID < out[j].SourceID
		}
		return out[i].StartedAt.After(out[j].StartedAt)
	})
	return out
}

func eventIncident(event awsEvent, status string, regionNames map[string]string) adapters.Incident {
	impact := strings.TrimSpace(event.RegionName)
	if impact == "" {
		region := strings.TrimSpace(arnRegion(event.ARN))
		if strings.EqualFold(region, "global") {
			impact = "Global"
		} else if name, ok := regionNames[region]; ok {
			impact = name
		} else {
			impact = region
		}
	}
	item := adapters.Incident{
		SourceID: event.ARN,
		Name:     awsIncidentName(event),
		Status:   status,
		Impact:   impact,
		URL:      incidentPage,
	}
	if at := parseEventTime(event.Date); !at.IsZero() {
		item.StartedAt = at
	}
	return item
}

func eventMatches(event awsEvent, selection string, global bool, globalKeys map[string]bool) bool {
	region := strings.TrimSpace(arnRegion(event.ARN))
	if global {
		return region == "" || strings.EqualFold(region, "global")
	}
	if strings.EqualFold(region, selection) {
		return true
	}
	for key := range event.ImpactedServices {
		if strings.HasSuffix(strings.TrimSpace(key), "-"+selection) {
			return true
		}
	}
	return false
}

func arnRegion(arn string) string {
	parts := strings.Split(arn, ":")
	if len(parts) >= 4 {
		return parts[3]
	}
	return ""
}

func awsIncidentName(event awsEvent) string {
	summary := strings.TrimSpace(strings.TrimPrefix(event.Summary, "[RESOLVED] "))
	name := strings.TrimSpace(event.ServiceName)
	if name == "" {
		name = strings.TrimSpace(event.Service)
	}
	if name == "" {
		name = summary
	}
	if name == "" {
		name = "AWS service event"
	}
	region := strings.TrimSpace(event.RegionName)
	if region != "" {
		name += " · " + region
	}
	if summary != "" && summary != strings.TrimSpace(event.ServiceName) && summary != strings.TrimSpace(event.Service) && summary != name {
		name += ": " + summary
	}
	return name
}

func parseEventTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	if at, err := time.Parse(time.RFC3339, value); err == nil {
		return at.UTC()
	}
	var seconds int64
	if _, err := fmt.Sscanf(value, "%d", &seconds); err == nil && seconds > 0 {
		return time.Unix(seconds, 0).UTC()
	}
	return time.Time{}
}

func resolvedTime(event awsHistoryEvent) time.Time {
	logs := event.EventLog
	for i := len(logs) - 1; i >= 0; i-- {
		if strings.TrimSpace(fmt.Sprint(logs[i].Status)) == "0" {
			if logs[i].Timestamp > 0 {
				return time.Unix(logs[i].Timestamp, 0).UTC()
			}
		}
	}
	for i := len(logs) - 1; i >= 0; i-- {
		summary := strings.ToLower(strings.TrimSpace(logs[i].Summary))
		if strings.HasPrefix(summary, "[resolved]") && logs[i].Timestamp > 0 {
			return time.Unix(logs[i].Timestamp, 0).UTC()
		}
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(event.Summary)), "[resolved]") {
		if at := parseEventTime(event.Date); !at.IsZero() {
			return at
		}
	}
	return time.Time{}
}

// getCached fetches a URL once per TTL. Concurrent misses wait on the same
// request, so every region service shares one catalog, events and history
// download instead of fetching them dozens of times.
func (a *AWS) getCached(ctx context.Context, target, accept string, ttl time.Duration, limit int64) (fetchResult, error) {
	if result, ok := a.cached(target, ttl); ok {
		return result, nil
	}
	value, err, _ := a.group.Do(target, func() (any, error) {
		if result, ok := a.cached(target, ttl); ok {
			return result, nil
		}
		body, status, retryAfter, err := a.get(ctx, target, accept, limit)
		if err != nil {
			return nil, &fetchError{err: err, status: status, retryAfter: retryAfter}
		}
		a.store(target, ttl, body, status)
		return fetchResult{body: body, status: status}, nil
	})
	if err != nil {
		return fetchResult{}, err
	}
	return value.(fetchResult), nil
}

func (a *AWS) cached(target string, ttl time.Duration) (fetchResult, bool) {
	if ttl <= 0 {
		return fetchResult{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	entry, ok := a.cache[target]
	if !ok {
		return fetchResult{}, false
	}
	if !a.now().Before(entry.expiresAt) {
		delete(a.cache, target)
		return fetchResult{}, false
	}
	return fetchResult{body: entry.body, status: entry.status}, true
}

func (a *AWS) store(target string, ttl time.Duration, body []byte, status int) {
	if ttl <= 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	for key, entry := range a.cache {
		if !now.Before(entry.expiresAt) {
			delete(a.cache, key)
		}
	}
	a.cache[target] = cachedResponse{body: body, status: status, expiresAt: now.Add(ttl)}
}

func (a *AWS) get(ctx context.Context, target, accept string, limit int64) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("aws: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("aws: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("aws: read %s: %w", target, err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("aws: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func gunzipIfNeeded(body []byte) ([]byte, error) {
	if len(body) < 2 || body[0] != 0x1f || body[1] != 0x8b {
		return body, nil
	}
	reader, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("aws: open gzip history: %w", err)
	}
	defer reader.Close()
	out, err := io.ReadAll(io.LimitReader(reader, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("aws: read gzip history: %w", err)
	}
	return out, nil
}

// decodeUTF16 turns the BOM-prefixed UTF-16 document the dashboard serves into
// UTF-8. The endpoint has used both byte orders, so both are accepted.
func decodeUTF16(body []byte) ([]byte, error) {
	if len(body) < 2 {
		return body, nil
	}
	var order binary.ByteOrder
	switch {
	case body[0] == 0xff && body[1] == 0xfe:
		order = binary.LittleEndian
		body = body[2:]
	case body[0] == 0xfe && body[1] == 0xff:
		order = binary.BigEndian
		body = body[2:]
	default:
		return body, nil
	}
	if len(body)%2 != 0 {
		return nil, fmt.Errorf("aws: odd UTF-16 body length")
	}
	units := make([]uint16, len(body)/2)
	for i := range units {
		units[i] = order.Uint16(body[i*2:])
	}
	return []byte(string(utf16.Decode(units))), nil
}

func init() {
	adapters.Register(NewAWS(nil))
}
