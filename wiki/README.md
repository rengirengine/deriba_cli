# Wiki

These Markdown files are the only source of the help pages of Deriba. People can read the pages in the terminal with `deriba help wiki`, on the website, in the dashboard and in the Mac app.

After you have edited a page, run this command in `deriba_cli`:

```sh
make wiki
```

The command checks the pages and their links, writes them into the three repositories, and builds the command line and the website again. The tests fail until all copies are up to date. To find outdated copies without changing them, run `wiki/update.sh --check`.

## Format

The name of the file determines the address of the page. The first lines contain these settings:

| Setting | Meaning |
|---|---|
| `title` | title of the page |
| `summary` | sentence below the title in the list of pages |
| `section` | group of the page in this list |
| `order` | position of the page in this list |
| `app: yes` | publishes the page in the Mac app as well |

You can use headings with `##` and `###`, paragraphs, lists, tables, quotations, blocks of code, `code`, **bold text** and links. Link to other pages by their file names, for example with `[Repairs](repairs.md#automatic-repairs)`.

If you want to limit a part of a page to the readers in this table, write the marker before the part and `<!-- end -->` after it. The part cannot contain another marker.

| Marker | Readers |
|---|---|
| `<!-- command line -->` | everybody except the users of the Mac app |
| `<!-- not app store -->` | everybody except the users of the Mac app from the App Store |
| `<!-- app store -->` | only the users of the Mac app from the App Store |

The app from the App Store can make only two repairs. Apple does not allow it to mention that people can buy Deriba on a website.

The files in [developers](developers) are not published.
