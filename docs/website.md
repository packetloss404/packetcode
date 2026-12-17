# PacketCode website

The public product website is hosted on [GitHub Pages](https://packetloss404.github.io/packetcode/).
Its source is `site/`; the terminal application and release installers remain
the source of truth for product behavior and download names.

## Build and preview

The website uses plain HTML, CSS, and JavaScript. Its build needs Node.js 20 or
newer (Node.js 24 recommended) and adds no runtime framework or package dependencies:

```bash
npm run build:site
npm run preview:site
```

Open `http://127.0.0.1:4177/packetcode/`. Set `SITE_PORT` to select another port.
The preview intentionally includes the `/packetcode/` prefix used by GitHub
project Pages, so relative links are checked under their real deployment path.

`scripts/build-site.mjs` produces `dist/site/`. Its public file list includes
the website, four original app screenshots and the references linked by the
offline HTML manual. It generates `.nojekyll` and leaves other files
in `dist/`, including compiled release artifacts, intact. Generated output is
ignored by Git and is rebuilt for every deployment.

The build rewrites links in the published manual and Markdown copies. The
offline manual retains its relative links within the checkout. Screenshots use
the site's shared image directory. Links to documents omitted from the
public file list open the corresponding source on GitHub.

Use relative URLs for internal page links and assets. Downloads point to the
repository's latest release assets; the website does not host executable files
or implement a separate installer.

## App screenshots

The gallery and README use the same real executable captures in `docs/images/`.
They show a local demo conversation, a pending file-edit approval, completed
background reviews, and the refreshed model picker in PacketCode v0.9.0. All
captures use the released executable in an isolated example project. The
[capture notes](images/README.md) record the app version, release checksum,
capture method, and regeneration tools. Click a gallery image to open the
enlarged viewer, zoom with + / −, fit the image to the screen, or open the
complete original. Arrow keys pan and Escape closes the viewer; closing returns
keyboard focus to the selected screenshot. The wider gallery previews focus on
the app inside each capture. The website build copies the original image files
without alteration.

When replacing captures, update each gallery link's `data-screenshot-crop`
bounds so both the preview and enlarged viewer focus on the current app area.

After publication, use the [capture guide](../tools/screenshots/README.md)
to refresh the images locally from the latest release. Inspect the diff
and run the browser checks before committing. No AI credentials are needed.

## Browser checks

Install the repository's pinned browser-test dependencies, then check the
actual static build in Chromium:

```bash
npm ci --ignore-scripts
npx playwright install chromium
npm run build:site
npm run test:site
```

The tests cover desktop and mobile layouts, navigation under `/packetcode/`,
installation tabs, clipboard commands, workspace screenshot tabs, the six
download targets, and the getting-started guide and offline manual. Failure
traces and screenshots are saved under `test-results/site/`, with the browser
report in `playwright-report/site/`. The existing offline-manual suite remains
available separately through `npm run test:browser`.

## Static publication

Build on the verified `main` checkout after refreshing the release screenshots.
Run `make site-check` or the commands above. Review the generated file list
and changed content before publication. Only the contents of `dist/site/`
belong in the root of the dedicated `gh-pages` branch, including `.nojekyll`.
Keep the working copy of that branch separate from your source checkout.

GitHub Pages uses **Deploy from a branch** with `gh-pages` and `/ (root)`.
GitHub runs its [managed Pages deployment](https://docs.github.com/en/pages/getting-started-with-github-pages/configuring-a-publishing-source-for-your-github-pages-site)
when that branch receives a push. This is the only permitted Actions run.
Application builds, tests, packaging and publishing stay local.

Verify the served home page, guide, offline manual, screenshots and release
links at the project URL. For a rollback, revert the deployment commit on
`gh-pages`, push the revert and repeat the checks. Preserve the existing
Pages domain and branch history.
