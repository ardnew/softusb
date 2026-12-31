# git-hooks

## Option 1: Set the Repository Hook Directory

Run these commands:

```bash
cd "$( git rev-parse --show-toplevel )"
git config set --local core.hooksPath internal/script/git-hooks
```

## Option 2: Create a Link for One Hook

Run these commands:

```bash
cd "$( git rev-parse --show-toplevel )"
ln -s {internal/script/git-,.git/}hooks/pre-commit
```
