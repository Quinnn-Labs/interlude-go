# Interlude Go SDK

The Go client for [Interlude](https://useinterlude.com), for servers, scripts and CLIs: table rows, file storage, your app's users, and managing projects and API keys.

```bash
go get github.com/quinnn-labs/interlude-go
```

```go
import interlude "github.com/quinnn-labs/interlude-go"
```

Every call takes a `context.Context`. A `Client` is safe for concurrent use.

## Tables

Once, from a setup program. Safe to run again: it adds what is missing and
leaves the rest alone.

```go
_, err := client.Table("todos").Create(ctx, []interlude.Column{
	{Name: "owner_id", Type: "uuid", NotNull: true},
	{Name: "title", Type: "text", NotNull: true},
	{Name: "done", Type: "boolean", NotNull: true, Default: false},
	{Name: "note", Type: "text"},
})

// Which rows your app's users may touch. Needs the owner's account session.
err = owner.Table("todos").SetAccess(ctx, interlude.AccessRules{
	OwnerColumn: "owner_id",
	Select: interlude.AccessOwner, Insert: interlude.AccessOwner,
	Update: interlude.AccessOwner, Delete: interlude.AccessOwner,
})

// A claim belongs to whoever made it; the list's owner may also see and clear
// it. AccessOwnerOrManager is for Select and Delete only.
err = owner.Table("claims").SetAccess(ctx, interlude.AccessRules{
	OwnerColumn: "claimer_id", ManagerColumn: "list_owner",
	Select: interlude.AccessOwnerOrManager, Insert: interlude.AccessOwner,
	Update: interlude.AccessNone, Delete: interlude.AccessOwnerOrManager,
})
```

## Rows, as your server

```go
client := interlude.NewClient(
	interlude.WithProjectID("proj_123"),
	interlude.WithAPIKey(os.Getenv("INTERLUDE_API_KEY")),
)
todos := client.Table("todos")

todo, err := todos.Insert(ctx, interlude.Row{"title": "Ship it", "done": false})
_, err = todos.Update(ctx, todo["id"].(string), interlude.Row{"done": true})

open, err := todos.List(ctx, &interlude.ListOptions{
	Filters: []interlude.Filter{{Column: "done", Op: interlude.OpEq, Value: false}},
	OrderBy: "created_at",
	Order:   "DESC",
})

// Paging: no total count, just whether there is more.
for offset := 0; ; offset += 100 {
	page, err := todos.Page(ctx, &interlude.ListOptions{Limit: 100, Offset: offset})
	if err != nil {
		return err
	}
	// ... page.Rows
	if !page.HasMore {
		break
	}
}

summary, err := todos.Summarize(ctx, &interlude.SummarizeOptions{GroupBy: "list"})

// Change or delete many rows, only if the filters match as many as you expect.
n, err := todos.UpdateMatching(ctx, interlude.Row{"done": true}, interlude.MatchingOptions{
	Filters:  []interlude.Filter{{Column: "list", Op: interlude.OpEq, Value: "inbox"}},
	Expected: 12,
})
```

`Row` is `map[string]any`. Numbers decode as `json.Number`, so a bigint column keeps every digit; call `.Int64()` or `.Float64()` on it.

## Files

```go
obj, err := client.Storage.UploadFile(ctx, "report.pdf")
obj, err = client.Storage.Upload(ctx, interlude.UploadInput{
	FileName: "notes.txt",
	Body:     strings.NewReader("hello"),
})
got, err := client.Storage.Get(ctx, obj.ID) // got.DownloadURL is presigned and expires
err = client.Storage.Delete(ctx, obj.ID)

// Public: anyone with obj.URL can open it, with no key or session. Fixed at upload.
obj, err = client.Storage.Upload(ctx, interlude.UploadInput{FileName: "logo.png", Body: f, Public: true})
link, err := client.Storage.PublicURL(obj.ID) // the same permanent link, from an ID
```

To let a browser app's signed-in users upload their own files (off by default), set the project's rules once with the owner's account session:

```go
_, err = client.Storage.SetAccess(ctx, interlude.StorageAccess{
	EndUserUploads: true,
	MaxFileBytes:   5 << 20,  // per file; zero takes the default, 5 MB
	MaxUserBytes:   50 << 20, // per user, all files; zero takes the default, 50 MB
	ContentTypes:   []string{"image/jpeg", "image/png"}, // empty accepts any
})
```

`Upload` measures `*os.File`s and readers with a `Len` method itself; for other readers set `Size`, or the body is read into memory to measure it. It never closes `Body`.

## Your app's users

Your app signs its users in with the JavaScript SDK and sends their access token to your server. Add the project's publishable key to work with it:

```go
client := interlude.NewClient(
	interlude.WithProjectID("proj_123"),
	interlude.WithAPIKey(os.Getenv("INTERLUDE_API_KEY")),
	interlude.WithPublishableKey("il_pk_v1_..."),
)

user, err := client.Auth.GetUser(ctx, r.Header.Get("Authorization")) // who sent this request? 401 if the token is bad

// Read and write rows *as that user*: the table's access rules apply, and the
// API key is not sent.
mine, err := client.AsUser(token).Table("todos").List(ctx, nil)
```

Prefer `AsUser` over the API key whenever you act on a user's behalf. The API key bypasses the access rules that keep one user out of another's rows.

## Projects and API keys

These act for an Interlude account, so they take an account credential rather than a project key:

```go
client := interlude.NewClient()
_, err := client.Account.SignIn(ctx, "you@example.com", password) // renews its token itself
// or: interlude.NewClient(interlude.WithAccessToken(token))      // used as is

project, err := client.Projects.Create(ctx, &interlude.CreateProjectRequest{
	Name: "My App", Slug: "my-app", Region: "eu-nuremberg-1",
})
key, err := client.APIKeys.Create(ctx, project.ID, &interlude.CreateAPIKeyRequest{Name: "server", Role: "DEVELOPER"})
fmt.Println(key.Key) // shown once; store it as a secret
```

## Organizations

```go
orgs := client.AsUser(token).Orgs()          // as one of your app's users
acme, _ := orgs.Create(ctx, "Acme", "")      // they own it
_, _ = orgs.Invite(ctx, acme.ID, "ada@acme.com", "admin")

// As the project, with the API key: every organization; create one for a user.
_, _ = client.Orgs().Create(ctx, "Globex", endUserID)

// Rows that belong to an organization.
_ = owner.Table("documents").SetAccess(ctx, interlude.AccessRules{
	OrgColumn: "org_id", Select: interlude.AccessOrg, Insert: interlude.AccessOrg,
	Update: interlude.AccessOrg, Delete: interlude.AccessOrgAdmin,
})
```

## Realtime and webhooks

Turn realtime on for a table (as the project owner), then listen. Listen
blocks until the context ends, reconnecting by itself; with the API key every
change arrives, as an end user only rows their access rules let them read.

```go
_ = owner.Table("orders").SetRealtime(ctx, true)

err := client.Table("orders").Listen(ctx, []string{"insert"}, func(c interlude.RowChange) {
	notifyKitchen(c.Record)
})
```

Webhooks POST each change to your server, signed, retried for about a day:

```go
hook, err := owner.Webhooks().Create(ctx, interlude.CreateWebhook{
	Table: "orders", Events: []string{"insert"}, URL: "https://example.com/hooks/interlude",
})
// hook.Secret is shown only now.

// On the receiver:
body, _ := io.ReadAll(r.Body)
event, err := interlude.VerifyWebhook(body, r.Header.Get("Interlude-Signature"), secret, 0)
```

## Push notifications

```go
sent, err := client.Push().Send(ctx, interlude.SendPush{
	ToUserID: order.UserID, Title: "Order shipped", URL: "/orders/" + order.ID,
})
```

Your apps register devices with the JavaScript SDK.

## Scheduled jobs

```go
job, err := owner.Schedules().Create(ctx, interlude.CreateSchedule{
	Name: "nightly cleanup", Cron: "0 2 * * *", Timezone: "Africa/Lagos",
	URL: "https://example.com/jobs/cleanup",
})
// job.Secret is shown only now.

// On the receiver:
run, err := interlude.VerifySchedule(body, r.Header.Get("Interlude-Signature"), secret, 0)

_, err = owner.Schedules().RunNow(ctx, job.ID) // test your endpoint without waiting
```

## Errors

Every failed call returns an `*interlude.Error` with `StatusCode`, `Code`, `Message` and `Details`. `StatusCode` is `0` when the SDK refused to send a request (`project_id_required`, `publishable_key_required`, `wrong_credential`, ...) or could not reach the API (`network_error`, which unwraps to the transport error, so `errors.Is(err, context.Canceled)` works). The codes are the API's own, shared with the JavaScript and Python SDKs.

```go
var ierr *interlude.Error
if errors.As(err, &ierr) {
	if expected, actual, ok := ierr.RowCountMismatch(); ok {
		log.Printf("filters matched %d rows, not %d", actual, expected)
	}
}
```

## Development

```bash
gofmt -l .
go vet ./...
go test -race ./...
```

## License

MIT
