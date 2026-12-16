# Image Signature Pipeline

This pipeline builds the container images for a released version of AI Services, publishes them to the `icr.io/ai-services-cicd` registry and signs them. Signing lets users confirm that an image really comes from this project and has not been changed.

The pipeline definition is in [`jenkinsfile-image-signature-pipeline`](./jenkinsfile-image-signature-pipeline).

## When to use it

Run this pipeline after a new version has been released (a Git tag such as `v0.4.0` exists in the [project-ai-services](https://github.com/IBM/project-ai-services) repository) and you need signed container images for that release.

## Before you start

- You need access to the Jenkins server where this pipeline is set up.
- The version you want to sign must already exist as a tag in the GitHub repository.

## How to run it

1. Open the image signature pipeline job in Jenkins.
2. Click **Build with Parameters**.
3. Fill in the parameters:

   | Parameter | Required | What to enter |
   |-----------|----------|---------------|
   | **VERSION** | Yes | The release to build and sign, for example `v0.4.0`. Type it exactly as the tag appears in GitHub, including the leading `v`. |
   | **EXCLUDED_IMAGES** | No | Images you do **not** want to build and sign. Leave it empty to include everything. Separate names with spaces or new lines. Only the names listed below are accepted. |

4. Click **Build**.
5. Wait for the run to finish. You can follow progress on the build page.

### Choosing images to exclude

By default every image is built and signed. If you only need some of them, list the ones to leave out in **EXCLUDED_IMAGES**, using these names:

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

#### Example: build and sign only the `ai-services` image

There is no "include" option, so to build a single image you exclude every other image. To build only `ai-services`, enter all the other names in **EXCLUDED_IMAGES** and leave `ai-services` out:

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

Only `ai-services` is built and signed. The OpenSearch image is picked up from the project files and is not controlled by this setting, so it is still signed.

## What the pipeline does

1. **Checks the excluded images.** It stops right away if **EXCLUDED_IMAGES** contains a name that is not recognised.
2. **Gets the code** for the version you entered.
3. **Looks up the OpenSearch image** in the project files. If it cannot be found, this step turns yellow and the run carries on without it.
4. **Builds and publishes the images.** Most are built at the same time to save time. The `tools` image is built for three processor types and combined into one image. A service that has no build file of its own is skipped.
5. **Prepares the signing keys and certificates.**
6. **Makes a list of the images to sign**, made up of the images that were built plus the OpenSearch image.
7. **Signs each image** in the list.
8. **Checks the signatures** to make sure they are valid.
9. **Saves the results** so you can download them from Jenkins.
10. **Cleans up** the temporary signing files, even if an earlier step failed.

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
  icr.io/ai-services-cicd/<image-name>:<tag>
```

A successful check prints details of the signature instead of an error.

## Finding the signature of an image (optional)

To find where the signature of an image is stored in the registry, log in with [cosign](https://docs.sigstore.dev/cosign/installation/) and use `cosign triangulate`:

```bash
cosign login icr.io -u iamapikey -p <IAM_API_KEY>
```

```bash
cosign triangulate icr.io/ai-services-cicd/digitize-service:v0.0.105

Command "triangulate" is deprecated, triangulate will be removed in v4.0.0 (see https://github.com/sigstore/cosign/issues/4696). Instead, please use `oras discover` or `cosign tree` to show referring artifacts
icr.io/ai-services-cicd/digitize-service:sha256-1c37963ccf0e297369665b0f617ba289add07698b5563bb154866d5f51abaae2.sig
```


The last line is the location of the signature file. It is the image digest with a `.sig` ending, stored in the same repository as the image.

## Troubleshooting

| Problem | What to do |
|---------|------------|
| The run stops at the first step with `Invalid value(s) in EXCLUDED_IMAGES` | One of the names you entered is not recognised. The error message lists the wrong value and the allowed names. Correct it and run again. |
| The run stops at the first step and mentions the version or tag | The version you entered does not exist. Check the spelling, including the `v`, and confirm the tag exists in GitHub. |
| The build is marked **Unstable** (yellow) | Either an image could not be built or published, or the OpenSearch image was not found. Images that failed are left out and **not signed**. Open the **Console Output** and look for lines starting with `Failed to build and publish`, or for `opensearch image not found`. Then run the pipeline again, or ask the CI/CD team for help. |
| The **Opensearch Image Lookup** step is yellow | No OpenSearch image was found in the project files for this version, so it is not signed. The other images are still signed. |
| An image you expected is missing from the signed list | Check that its name is not in **EXCLUDED_IMAGES**. For a service image, also look in the **Console Output** for `Makefile not found`, which means that service has no build file for this version and was skipped. |
| Run fails at any other step | Open the build's **Console Output**, find the step marked in red, and share the error with the CI/CD team. |
