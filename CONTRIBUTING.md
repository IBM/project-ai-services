# Contributing

This project is [Apache 2.0 Licenced](https://github.com/IBM/project-ai-services/blob/main/LICENSE) and welcomes external contributions. When contributing to this repository, please first discuss the change you wish to make via an [issue](https://github.com/IBM/project-ai-services/issues).

Please note we have a [code of conduct](https://github.com/IBM/project-ai-services/blob/main/CODE_OF_CONDUCT.md), please follow it in all your interactions with the project.

# Issues

 - If you find any issue with the code or documentation please submit an [issue](https://github.com/IBM/project-ai-services/issues).
 - It is best to check out existing issues first to see if a similar one is open or has already been discussed.

# Pull Request Process

 - To contribute code or documentation, please submit a [pull request](https://github.com/IBM/project-ai-services/pulls).
 - Always take the latest update from upstream/main before creating a pull request.
 - Ensure your changes work fine and have no syntax problems. Also, verify that it does not break the existing code flow.
 - Update the README.md or relevant documents with details of changes to the code. This includes variables change, added or updated feature, change in steps, dependencies change, etc.
 - Make use of proper commit message. Mention the issue# which you are planning to address eg: Fixes #38.
 - After creating the pull request ensure you implement all the review comments given if any. Pull request will be merged only when it has at least two approvals from the list of reviewers.
 - Please read [Developer Certificate of Origin](https://github.com/IBM/project-ai-services/blob/main/DCO1.1.txt) and sign-off your commit using command `git commit -s`.

# Container Images

 - Do not edit an image tag by hand, in a Makefile or in an `ai-services/assets/**/values.yaml`. Image tags are derived from the content of each image's folder (`<branch>-<content hash>`) and the `ai-services` binary embeds them at build time.
 - Changing a file under an image's folder is enough: the images workflow builds and pushes the new image when the pull request is opened, and reuses every image whose content did not change.
 - A new image is added to [`hack/images.yaml`](hack/images.yaml). `hack/lint-images.sh --strict` and `hack/tests/images_test.sh` run on every pull request.
 - See [Content-addressed image tags](docs/proposals/content-addressed-image-tags.md) for the design and [`ai-services/aiservices-podman-dev-guide.md`](ai-services/aiservices-podman-dev-guide.md) for building locally.

# Spec Formatting Conventions
Documents in this repository will adhere to the following rules:

 - Lines are wrapped at 80 columns (when possible)
 - Use spaces to indent your code. Do not use tab character, instead can use 2/4 spaces.