# GitHub Actions

`github-actions.yml` is the workflow verbatim. It is parked with a suffix because
the personal access token used for the push does not carry the `workflow` scope
GitHub requires for a file under `.github/workflows/`.

To enable it, either grant the token `workflow` scope, then:

```bash
mkdir -p .github/workflows && git mv ci/github-actions.yml .github/workflows/ci.yml
git commit --amend --no-edit && git push --force
```

or create `.github/workflows/ci.yml` through the GitHub web UI and paste the
file. The same checks run on GitLab through `.gitlab-ci.yml`, which needs no
special scope.
