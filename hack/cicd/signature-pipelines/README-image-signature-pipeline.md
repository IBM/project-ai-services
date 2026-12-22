# Image Signature Pipeline

This pipeline signs the container images of a released version of AI Services in the `icr.io/ai-services-cicd` registry. It does not build anything: the images were already built and pushed by the [images workflow](../../../.github/workflows/images.yml), and are found again by their content. Signing lets users confirm that an image really comes from this project and has not been changed.

The pipeline definition is in [`jenkinsfile-image-signature-pipeline`](./jenkinsfile-image-signature-pipeline).

## When to use it

Run this pipeline after a new version has been released (a Git tag such as `v0.4.0` exists in the [project-ai-services](https://github.com/IBM/project-ai-services) repository) and you need signed container images for that release.

## Before you start

- You need access to the Jenkins server where this pipeline is set up.
- The version you want to sign must already exist as a tag in the GitHub repository.
- The images workflow must have run on the release branch (`release-<major>.<minor>`, for example `release-0.4` for `v0.4.0`) or on `main`. Images are tagged `<branch>-<content hash>` and the pipeline looks each one up in that order. If one is missing, the run stops and names it. Nothing is rebuilt and nothing is signed partially.

## How to run it

1. Open the image signature pipeline job in Jenkins.
2. Click **Build with Parameters**.
3. Fill in the parameters:

   | Parameter | Required | What to enter |
   |-----------|----------|---------------|
   | **VERSION** | Yes | The release whose images to sign, for example `v0.4.0`. Type it exactly as the tag appears in GitHub, including the leading `v`. |
   | **EXCLUDED_IMAGES** | No | Images you do **not** want to sign. Leave it empty to include everything. Separate names with spaces or new lines. Only the names listed below are accepted. |

4. Click **Build**.
5. Wait for the run to finish. You can follow progress on the build page.

### Choosing images to exclude

By default every image is signed. If you only need some of them, list the ones to leave out in **EXCLUDED_IMAGES**, using these names:

```
service-base      chatbot-service    digitize-service   extract-service
summarize-service similarity-service translate-service   forecast-service
caddy             litellm            postgres           tools
ai-services       ai-services-mcp    catalog-ui         digitize-ui
chatbot-ui
```

For example, to skip the UI images, enter:

```
catalog-ui digitize-ui chatbot-ui
```

The names are checked at the very start of the run. If any name is not in the list above (for example a typo such as `ai-service`), the run stops straight away with an error that shows the wrong value and the names that are allowed. Nothing is built or signed in that case.

#### Example: sign only the `ai-services` image

There is no "include" option, so to sign a single image you exclude every other image. To sign only `ai-services`, enter all the other names in **EXCLUDED_IMAGES** and leave `ai-services` out:

```
service-base
chatbot-service
digitize-service
extract-service
summarize-service
similarity-service
translate-service
forecast-service
caddy
litellm
postgres
tools
ai-services-mcp
catalog-ui
digitize-ui
chatbot-ui
```

Only `ai-services` is signed. The OpenSearch image is picked up from the project files and is not controlled by this setting, so it is still signed.

## What the pipeline does

1. **Checks the inputs.** It stops right away if **EXCLUDED_IMAGES** contains a name that is not recognised, or if **VERSION** is not a version such as `v0.4.0`. It derives the release branch from the version.
2. **Prepares the signing keys and certificates.**
3. **Gets the code** for the version you entered and **looks up every image** of `hack/images.yaml` by content in the registry: `release-<major>.<minor>-<hash>`, then `main-<hash>`. These are the images the release binaries embed. If any is missing, the run fails.
4. **Looks up the OpenSearch image** in the project files. It is not built from this repository. If it cannot be found, this step turns yellow and the run carries on without it.
5. **Makes a list of the images to sign**, made up of the resolved images (minus the excluded ones) plus the OpenSearch image.
6. **Signs each image** in the list, then **checks the signatures** to make sure they are valid.
7. **Saves the results** so you can download them from Jenkins.
8. **Cleans up** the temporary signing files, even if an earlier step failed.

The signatures belong to the image digest, so they stay valid when `hack/promote-release.sh` copies the images to the production registry and adds the `<version>` alias.

## Getting the results

When the run finishes, open the build page in Jenkins and download the files listed under the build's artifacts. The most important one is:

| File | What it is |
|------|------------|
| `cosign.pub` | The public key anyone can use to check the image signatures |

The signatures themselves are stored in the registry next to each image, so there is nothing else to download.

## Checking a signed image (optional)

Anyone with `cosign.pub` can check an image using [cosign](https://docs.sigstore.dev/cosign/installation/):

```bash
cosign verify \
  --key cosign.pub \
  --insecure-ignore-tlog=true \
  icr.io/ai-services-cicd/<image-name>:<branch>-<content hash>
```

A successful check prints details of the signature instead of an error.

## Finding the signature of an image (optional)

To find where the signature of an image is stored in the registry, log in with [cosign](https://docs.sigstore.dev/cosign/installation/) and use `cosign triangulate`:

```bash
cosign login icr.io -u iamapikey -p <IAM_API_KEY>
```

```bash
cosign triangulate icr.io/ai-services-cicd/digitize-service:release-0.4-0123456789ab

Command "triangulate" is deprecated, triangulate will be removed in v4.0.0 (see https://github.com/sigstore/cosign/issues/4696). Instead, please use `oras discover` or `cosign tree` to show referring artifacts
icr.io/ai-services-cicd/digitize-service:sha256-1c37963ccf0e297369665b0f617ba289add07698b5563bb154866d5f51abaae2.sig
```


The last line is the location of the signature file. It is the image digest with a `.sig` ending, stored in the same repository as the image.

## Troubleshooting

| Problem | What to do |
|---------|------------|
| The run stops at the first step with `Invalid value(s) in EXCLUDED_IMAGES` | One of the names you entered is not recognised. The error message lists the wrong value and the allowed names. Correct it and run again. |
| The run stops at the first step and says the version is not a version | **VERSION** must look like `v0.4.0` or `v0.4.0-rc.1`. Check the spelling, including the `v`. |
| The run fails at **Generate Image List** and names images that were not found | The images workflow has not pushed the images of this commit yet, or the tag was cut from a commit that never went through it. Run the images workflow on the release branch, wait for it to finish, then run this pipeline again. |
| The build is marked **Unstable** (yellow) | The OpenSearch image was not found in the project files for this version. It is left out and not signed. The other images are still signed. |
| An image you expected is missing from the signed list | Check that its name is not in **EXCLUDED_IMAGES**. |
| Run fails at any other step | Open the build's **Console Output**, find the step marked in red, and share the error with the CI/CD team. |
