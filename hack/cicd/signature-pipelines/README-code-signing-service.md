# Code Signing Pipeline

This pipeline builds the `ai-services` command-line binaries for a released version and signs them. Signing lets users confirm that a binary really comes from this project and has not been changed.

The pipeline definition is in [`jenkinsfile-code-signing-service`](./jenkinsfile-code-signing-service).

## When to use it

Run this pipeline after a new version has been released (a Git tag such as `v0.2.0` exists in the [project-ai-services](https://github.com/IBM/project-ai-services) repository) and you need signed binaries for that release.

## Before you start

- You need access to the Jenkins server where this pipeline is set up.
- The version you want to sign must already exist as a tag in the GitHub repository.

## How to run it

1. Open the code signing pipeline job in Jenkins.
2. Click **Build with Parameters**.
3. Enter the **VERSION** you want to sign, for example `v0.2.0`.
   - Type it exactly as the tag appears in GitHub, including the leading `v`.
4. Click **Build**.
5. Wait for the run to finish. You can follow progress on the build page.

## What the pipeline does

1. **Checks the version.** It stops right away if the version you entered is not found in the repository.
2. **Prepares the signing keys and certificates.**
3. **Gets the code** for the version you entered and **builds the binaries**.
4. **Signs each binary** and creates a signature file for it.
5. **Checks the signatures** to make sure they are valid.
6. **Saves the results** as a single downloadable file.

## Getting the results

When the run succeeds, open the build page in Jenkins and download this file from the build's artifacts:

```
release-<VERSION>-artifacts.tar.gz
```

For example, `release-v0.2.0-artifacts.tar.gz`. It contains:

| File | What it is |
|------|------------|
| Binaries | The built `ai-services` programs |
| `<binary>.sig` | The signature for each binary |
| `cosign.pub` | The public key used to check the signatures |

## Checking a signed binary (optional)

Anyone with the files above can check a binary using [cosign](https://docs.sigstore.dev/cosign/installation/):

```bash
cosign verify-blob \
  --key cosign.pub \
  --insecure-ignore-tlog \
  --signature <binary>.sig \
  <binary>
```

A successful check prints `Verified OK`.

## Troubleshooting

| Problem | What to do |
|---------|------------|
| `VERSION parameter is required` | You left the version empty. Enter a version and run again. |
| `Failed to find tag <VERSION> in repository` | The version does not exist. Check the spelling, including the `v`, and confirm the tag exists in GitHub. |
| Run fails at any other step | Open the build's **Console Output**, find the step marked in red, and share the error with the CI/CD team. |
