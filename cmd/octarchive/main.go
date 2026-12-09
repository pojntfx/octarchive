package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"codeberg.org/mvdkleijn/forgejo-sdk/forgejo"
	"github.com/adrg/xdg"
	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/transport"
	gtransport "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/google/go-github/v92/github"
	"github.com/schollz/progressbar/v3"
	"golang.org/x/oauth2"
	"golang.org/x/sync/errgroup"
	"tangled.org/core/api/org_tangled"
)

type forgeType string

const (
	forgeTypeGitHub  forgeType = "github"
	forgeTypeForgejo forgeType = "forgejo"
	forgeTypeTangled forgeType = "tangled"
)

const tangledUserAgent = "octarchive/1.0 (+https://github.com/pojntfx/octarchive)"

type repoInfo struct {
	filePath string
	cloneURL string
}

func newGithubClient(ctx context.Context, api string, token string) (*github.Client, error) {
	if token == "" {
		return github.NewClient(
			github.WithEnterpriseURLs(api, api),
		)
	}

	return github.NewClient(
		github.WithEnterpriseURLs(api, api),
		github.WithHTTPClient(oauth2.NewClient(
			ctx,
			oauth2.StaticTokenSource(
				&oauth2.Token{
					AccessToken: token,
				},
			),
		)),
	)
}

func newForgejoClient(ctx context.Context, api string, token string) (*forgejo.Client, error) {
	baseURL, err := url.Parse(api)
	if err != nil {
		return nil, err
	}

	baseURL.Path = strings.TrimSuffix(baseURL.Path, "/")
	baseURL.Path = strings.TrimSuffix(baseURL.Path, "/api/v1")
	baseURL.RawPath = ""

	return forgejo.NewClient(
		baseURL.String(),
		forgejo.SetContext(ctx),
		forgejo.SetToken(token),
	)
}

func newTangledClient(api string) *atclient.APIClient {
	client := atclient.NewAPIClient(api)
	client.Headers.Set("User-Agent", tangledUserAgent)

	return client
}

func resolveTangledDID(ctx context.Context, dir identity.Directory, handle string) syntax.DID {
	if did, err := syntax.ParseDID(handle); err == nil {
		return did
	}

	parsedHandle, err := syntax.ParseHandle(handle)
	if err != nil {
		panic(err)
	}

	ident, err := dir.LookupHandle(ctx, parsedHandle)
	if err != nil {
		panic(err)
	}

	return ident.DID
}

// TODO: Use a fast-forward-only pull once available
func updateWorkspaceRepo(repository *git.Repository, auth transport.AuthMethod, log *slog.Logger) error {
	worktree, err := repository.Worktree()
	if err != nil {
		return err
	}

	status, err := worktree.Status()
	if err != nil {
		return err
	}

	for file, fileStatus := range status {
		if fileStatus.Staging == git.Untracked && fileStatus.Worktree == git.Untracked {
			continue
		}

		log.Warn("Skipped workspace repo, local changes", "file", file)

		return nil
	}

	log.Info("Updating workspace repo")

	if err := repository.Fetch(&git.FetchOptions{
		RemoteName: "origin",
		Auth:       auth,
	}); err != nil && !errors.Is(err, git.NoErrAlreadyUpToDate) {
		log.Warn("Skipped workspace repo, cannot fetch", "err", err)

		return nil
	}

	head, err := repository.Head()
	if err != nil {
		log.Warn("Skipped workspace repo, cannot read HEAD", "err", err)

		return nil
	}

	remoteRef, err := repository.Reference(plumbing.NewRemoteReferenceName("origin", head.Name().Short()), true)
	if err != nil {
		log.Warn("Skipped workspace repo, no tracking branch", "branch", head.Name().Short())

		return nil
	}

	headCommit, err := repository.CommitObject(head.Hash())
	if err != nil {
		return err
	}

	remoteCommit, err := repository.CommitObject(remoteRef.Hash())
	if err != nil {
		return err
	}

	if headCommit.Hash == remoteCommit.Hash {
		log.Info("Workspace repo already up to date")

		return nil
	}

	isAncestor, err := headCommit.IsAncestor(remoteCommit)
	if err != nil {
		return err
	}

	if !isAncestor {
		log.Warn("Skipped workspace repo, diverged from origin", "branch", head.Name().Short())

		return nil
	}

	if err := worktree.Reset(&git.ResetOptions{
		Commit: remoteCommit.Hash,
		Mode:   git.HardReset,
	}); err != nil {
		return err
	}

	log.Info("Updated workspace repo")

	return nil
}

func main() {
	verbosity := flag.String("verbosity", "info", "Log level (debug, info, warn, error)")
	orgs := flag.Bool("orgs", false, "Also clone repos of all orgs that the user is part of")
	forgeKind := flag.String("type", string(forgeTypeGitHub), "Forge type to use (github, forgejo, tangled) (can also be set using the FORGE_TYPE env variable)")
	handle := flag.String("handle", "", "Handle to clone repos for, required for tangled and without a token (can also be set using the FORGE_HANDLE env variable)")
	api := flag.String("api", "https://api.github.com/", "GitHub/Forgejo/Tangled API endpoint to use (can also be set using the FORGE_API env variable)")
	token := flag.String("token", "", "GitHub/Forgejo API access token (can also be set using the FORGE_TOKEN env variable)")
	tokenFile := flag.String("token-file", "", "Path to a file that contains the GitHub/Forgejo API access token")
	dst := flag.String("dst", filepath.Join(xdg.DataHome, "octarchive"), "Base directory to clone repos into")
	maintain := flag.Bool("maintain", false, "Clone and update working copies in the --dst directory instead of writing a timestamped snapshot")
	timestamp := flag.String("timestamp", strconv.FormatInt(time.Now().Unix(), 10), "Timestamp to use as the directory for this clone session")
	fresh := flag.Bool("fresh", false, "Clear timestamp directory before starting to clone")
	dryRun := flag.Bool("dry-run", false, "Do everything except clone the repos")
	excludePrivate := flag.Bool("exclude-private", false, "Do not clone private repos (Tangled private repos are not supported, so they are always skipped)")
	excludeArchived := flag.Bool("exclude-archived", false, "Do not clone archived repos (Tangled repos have no archived state, so the flag has no effect there)")
	excludeOrgs := map[string]struct{}{}
	flag.Func("exclude-orgs", "Comma-separated list of orgs to not clone", func(value string) error {
		for _, org := range strings.Split(value, ",") {
			org = strings.TrimSpace(org)
			if org == "" {
				continue
			}

			excludeOrgs[strings.ToLower(org)] = struct{}{}
		}

		return nil
	})
	concurrency := flag.Int("concurrency", runtime.NumCPU(), "Maximum amount of repositories to clone concurrently")
	shallow := flag.Bool("shallow", false, "Perform a shallow clone with depth=1 and only the main branch")
	retries := flag.Int("retries", 3, "Maximum number of retry attempts for each clone operation")

	flag.Parse()

	var level slog.Level
	if err := level.UnmarshalText([]byte(*verbosity)); err != nil {
		panic(err)
	}

	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{
		Level: level,
	}))

	if apiEnv := os.Getenv("FORGE_API"); apiEnv != "" {
		*api = apiEnv
	}

	if typeEnv := os.Getenv("FORGE_TYPE"); typeEnv != "" {
		*forgeKind = typeEnv
	}

	if handleEnv := os.Getenv("FORGE_HANDLE"); handleEnv != "" {
		*handle = handleEnv
	}

	if tokenEnv := os.Getenv("FORGE_TOKEN"); tokenEnv != "" {
		*token = tokenEnv
	}

	if *tokenFile != "" {
		tokenFileContents, err := os.ReadFile(*tokenFile)
		if err != nil {
			panic(err)
		}

		*token = strings.TrimSpace(string(tokenFileContents))
	}

	tokenless := strings.TrimSpace(*token) == ""

	if tokenless && forgeType(*forgeKind) != forgeTypeTangled && *handle == "" {
		panic("missing token or handle")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	apiURL, err := url.Parse(*api)
	if err != nil {
		panic(err)
	}
	hostname := apiURL.Hostname()

	dstRoot := filepath.Join(*dst, hostname, *timestamp)
	if *maintain {
		dstRoot = *dst
	}

	log = log.With("hostname", hostname, "type", *forgeKind)

	var (
		githubClient  *github.Client
		forgejoClient *forgejo.Client
		tangledClient *atclient.APIClient
		tangledDir    identity.Directory
	)

	switch forgeType(*forgeKind) {
	case forgeTypeGitHub:
		githubClient, err = newGithubClient(ctx, *api, *token)
	case forgeTypeForgejo:
		forgejoClient, err = newForgejoClient(ctx, *api, *token)
	case forgeTypeTangled:
		tangledClient = newTangledClient(*api)
		tangledDir = identity.DefaultDirectory()
	default:
		panic("invalid forge type " + *forgeKind)
	}
	if err != nil {
		panic(err)
	}

	log.Info("Getting user")

	var login string
	switch forgeType(*forgeKind) {
	case forgeTypeGitHub:
		if tokenless {
			login = *handle
		} else {
			user, _, err := githubClient.Users.Get(ctx, "")
			if err != nil {
				panic(err)
			}

			login = user.GetLogin()
		}
	case forgeTypeForgejo:
		if tokenless {
			login = *handle
		} else {
			user, _, err := forgejoClient.GetMyUserInfo()
			if err != nil {
				panic(err)
			}

			login = user.UserName
		}
	case forgeTypeTangled:
		if *handle == "" {
			panic("missing handle")
		}

		login = *handle
	}

	log.Debug("Got user", "user", login)

	var auth transport.AuthMethod
	if !tokenless {
		auth = &gtransport.BasicAuth{
			Username: login,
			Password: *token,
		}
	}

	if *orgs && forgeType(*forgeKind) == forgeTypeTangled {
		panic("--orgs is not supported for tangled")
	}

	if tokenless && forgeType(*forgeKind) != forgeTypeTangled {
		log.Warn("No token, so only public repos are cloned")
	}

	log.Info("Getting organizations for user")

	organizationSlugs := []string{}
	if *orgs {
		switch forgeType(*forgeKind) {
		case forgeTypeGitHub:
			owner := ""
			if tokenless {
				owner = *handle
			}

			opts := &github.ListOptions{PerPage: 100}
			for {
				organizations, res, err := githubClient.Organizations.List(ctx, owner, opts)
				if err != nil {
					panic(err)
				}

				for _, organization := range organizations {
					organizationSlugs = append(organizationSlugs, organization.GetLogin())
				}

				if res.NextPage == 0 {
					break
				}

				opts.Page = res.NextPage
			}
		case forgeTypeForgejo:
			opts := forgejo.ListOrgsOptions{PageSize: 100}
			for {
				var (
					organizations []*forgejo.Organization
					res           *forgejo.Response
				)

				if tokenless {
					organizations, res, err = forgejoClient.ListUserOrgs(*handle, opts)
				} else {
					organizations, res, err = forgejoClient.ListMyOrgs(opts)
				}
				if err != nil {
					panic(err)
				}

				for _, organization := range organizations {
					organizationSlugs = append(organizationSlugs, organization.UserName)
				}

				if res == nil || res.NextPage == 0 {
					break
				}

				opts.Page = res.NextPage
			}
		}
	}

	if len(excludeOrgs) > 0 && !*orgs {
		log.Warn("Ignoring --exclude-orgs because --orgs was not set")
	}

	slugs := []string{login}
	for _, slug := range organizationSlugs {
		if _, ok := excludeOrgs[strings.ToLower(slug)]; ok {
			log.Info("Skipped org", "organization", slug)

			continue
		}

		slugs = append(slugs, slug)
	}

	log.Debug("Got organizations for user", "organizations", slugs)

	allowedOwners := map[string]struct{}{}
	for _, slug := range slugs {
		allowedOwners[strings.ToLower(slug)] = struct{}{}
	}

	var repos []repoInfo
	switch forgeType(*forgeKind) {
	case forgeTypeGitHub:
		addRepo := func(owner string, repo *github.Repository) {
			if _, ok := allowedOwners[strings.ToLower(owner)]; !ok {
				return
			}

			if repo.GetPrivate() && *excludePrivate {
				log.Info("Skipped private repo", "fullName", repo.GetFullName())

				return
			}

			if repo.GetArchived() && *excludeArchived {
				log.Info("Skipped archived repo", "fullName", repo.GetFullName())

				return
			}

			log.Debug("Got repo for organization", "organization", owner, "fullName", repo.GetFullName(), "cloneURL", repo.GetCloneURL())

			repos = append(repos, repoInfo{
				filePath: filepath.Join(dstRoot, owner, repo.GetName()),
				cloneURL: repo.GetCloneURL(),
			})
		}

		if tokenless {
			for _, slug := range slugs {
				opts := &github.RepositoryListByUserOptions{PerPage: 100}
				for {
					userRepos, res, err := githubClient.Repositories.ListByUser(ctx, slug, opts)
					if err != nil {
						panic(err)
					}

					for _, repo := range userRepos {
						addRepo(slug, repo)
					}

					if res.NextPage == 0 {
						break
					}

					opts.Page = res.NextPage
				}
			}

			break
		}

		opts := &github.RepositoryListByAuthenticatedUserOptions{PerPage: 100}
		for {
			myRepos, res, err := githubClient.Repositories.ListByAuthenticatedUser(ctx, opts)
			if err != nil {
				panic(err)
			}

			for _, repo := range myRepos {
				addRepo(repo.GetOwner().GetLogin(), repo)
			}

			if res.NextPage == 0 {
				break
			}

			opts.Page = res.NextPage
		}
	case forgeTypeForgejo:
		addRepo := func(owner string, repo *forgejo.Repository) {
			if _, ok := allowedOwners[strings.ToLower(owner)]; !ok {
				return
			}

			if repo.Private && *excludePrivate {
				log.Info("Skipped private repo", "fullName", repo.FullName)

				return
			}

			if repo.Archived && *excludeArchived {
				log.Info("Skipped archived repo", "fullName", repo.FullName)

				return
			}

			log.Debug("Got repo for organization", "organization", owner, "fullName", repo.FullName, "cloneURL", repo.CloneURL)

			repos = append(repos, repoInfo{
				filePath: filepath.Join(dstRoot, owner, repo.Name),
				cloneURL: repo.CloneURL,
			})
		}

		for _, slug := range slugs {
			opts := forgejo.ListReposOptions{PageSize: 100}
			for {
				userRepos, res, err := forgejoClient.ListUserRepos(slug, opts)
				if err != nil {
					panic(err)
				}

				for _, repo := range userRepos {
					addRepo(slug, repo)
				}

				if res == nil || res.NextPage == 0 {
					break
				}

				opts.Page = res.NextPage
			}
		}
	case forgeTypeTangled:
		owner := resolveTangledDID(ctx, tangledDir, *handle)

		cursor := ""
		for {
			page, err := org_tangled.RepoListRepos(ctx, tangledClient, cursor, 100, 0, "", string(owner))
			if err != nil {
				panic(err)
			}

			for _, item := range page.Items {
				if item.Value == nil {
					continue
				}

				manifest, ok := item.Value.Val.(*org_tangled.RepoManifest)
				if !ok || manifest.Declaration == nil {
					continue
				}

				if manifest.Visibility != nil && *manifest.Visibility != "public" {
					continue
				}

				name := manifest.Declaration.Name

				project, err := org_tangled.RepoGetRepoByName(ctx, tangledClient, name, string(owner))
				if err != nil {
					panic(err)
				}

				if project.Knot == nil {
					continue
				}

				uri, err := syntax.ParseATURI(project.Uri)
				if err != nil {
					panic(err)
				}

				cloneURL := (&url.URL{Scheme: "https", Host: *project.Knot}).JoinPath(string(uri.Authority())).String()

				log.Debug("Got repo for organization", "organization", *handle, "fullName", path.Join(*handle, name), "cloneURL", cloneURL)

				repos = append(repos, repoInfo{
					filePath: filepath.Join(dstRoot, *handle, name),
					cloneURL: cloneURL,
				})
			}

			if page.Cursor == nil || *page.Cursor == "" {
				break
			}

			cursor = *page.Cursor
		}
	}

	if *maintain {
		var (
			uniqueRepos []repoInfo
			usedPaths   = map[string]struct{}{}
		)
		for _, repo := range repos {
			if _, ok := usedPaths[repo.filePath]; ok {
				log.Warn("Skipped repo, workspace path already used", "filePath", repo.filePath)

				continue
			}

			usedPaths[repo.filePath] = struct{}{}

			uniqueRepos = append(uniqueRepos, repo)
		}

		repos = uniqueRepos
	}

	bar := progressbar.NewOptions(
		len(repos),
		progressbar.OptionSetDescription("Cloning"),
		progressbar.OptionSetItsString("repo"),
		progressbar.OptionSetWriter(os.Stderr),
		progressbar.OptionThrottle(100*time.Millisecond),
		progressbar.OptionShowCount(),
		progressbar.OptionShowIts(),
		progressbar.OptionFullWidth(),
		// VT-100 compatibility
		progressbar.OptionUseANSICodes(true),
		progressbar.OptionSetTheme(progressbar.Theme{
			Saucer:        "=",
			SaucerHead:    ">",
			SaucerPadding: " ",
			BarStart:      "[",
			BarEnd:        "]",
		}),
	)

	if *dryRun {
		log.Info("Dry run, not cloning repos", "repos", len(repos))
	}

	if *fresh && !*dryRun {
		if err := os.RemoveAll(filepath.Join(*dst, hostname, *timestamp)); err != nil {
			panic(err)
		}
	}

	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(*concurrency)

	for _, repo := range repos {
		g.Go(func() error {
			defer bar.Add(1)

			log := log.With("cloneURL", repo.cloneURL, "filePath", repo.filePath)

			bar.RenderBlank()

			if *dryRun {
				return nil
			}

			opts := &git.CloneOptions{
				Progress: func() io.Writer {
					if level == slog.LevelDebug {
						return os.Stderr
					}

					return nil
				}(),
				URL:  repo.cloneURL,
				Auth: auth,
			}

			if *shallow {
				opts.Depth = 1
				opts.SingleBranch = true
			}

			if *maintain {
				if _, err := os.Stat(repo.filePath); !errors.Is(err, os.ErrNotExist) {
					repository, err := git.PlainOpen(repo.filePath)
					if err != nil {
						log.Warn("Skipped workspace repo, not a git checkout")

						return nil
					}

					return updateWorkspaceRepo(repository, opts.Auth, log)
				}
			}

			log.Info("Cloning repo")

			var lastErr error
			for attempt := range *retries {
				if err := os.RemoveAll(repo.filePath); err != nil {
					return err
				}

				if err := os.MkdirAll(repo.filePath, os.ModePerm); err != nil {
					return err
				}

				if _, err := git.PlainClone(repo.filePath, false, opts); err != nil {
					if errors.Is(err, transport.ErrEmptyRemoteRepository) {
						log.Info("Skipped empty repo")

						return nil
					}

					lastErr = err
					log.Warn("Clone attempt failed", "attempt", attempt+1, "maxRetries", *retries, "err", err)

					continue
				}

				log.Info("Cloned repo")

				return nil
			}

			return lastErr
		})
	}

	if err := g.Wait(); err != nil {
		panic(err)
	}
}
