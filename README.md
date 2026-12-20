# go-packages

Shared Go packages from Script.

The module `github.com/script-development/go-packages` uses the standard library only. Its `go.mod` requires nothing, and the gate fails if that changes.

## The analyzers

`github.com/script-development/go-packages/analyzers` is a second module, requiring `golang.org/x/tools`, and `github.com/golangci/plugin-module-register` for `analyzers/golangci` alone. An app runs it from its gate and never links it into a binary. It holds these `go/analysis` analyzers:

| Analyzer | Reports | Its flags |
|---|---|---|
| `layers` | a package the layer table doesn't place, and an import of the module's own packages that its layer may not make | `-layers.table`: a JSON file with `module`, each package's layer under `packages`, and under `may` the other layers each layer may import. A package is named relative to `module`, or by its full import path when it is outside the module: an import of such a package, standard ones included, is judged as one of the module's own, and an import of one not placed is free. A name without a domain places both the module's package at that path and the outside package with it, so place the module's own package under a name that isn't a standard one |
| `environment` | `os.Getenv` and `os.LookupEnv` outside the listed packages, test files aside | `-environment.allow`: comma-separated import paths |
| `httptimeouts` | an `http.Client` without a positive `Timeout`, made on its own, in an array or slice, or as a type defined over one, and every use of the default client | |
| `transactions` | `database/sql`'s `Begin` and `BeginTx`, called on a `*sql.DB` or `*sql.Conn` or through an interface one satisfies, outside the listed packages, test files aside | `-transactions.allow`: comma-separated import paths |
| `printing` | `print`, `println`, `fmt.Print*`, `log.Print*`, `log.Fatal*`, `log.Panic*`, and `fmt.Fprint*` to `os.Stdout` or `os.Stderr`, converted or not, or held as a value, outside package `main` and test files. A writer held in a variable or a field, or passed in, isn't followed | |
| `subtests` | a `(*testing.T).Run` whose name doesn't start with `should `, or can't be read, as when `Run` is held as a value | |
| `actionshape` | an exported struct in the listed packages that isn't an action: one exported method, `Execute(ctx context.Context, in)`, and a `NewX` function returning it. Test files aside | `-actionshape.packages`: comma-separated import paths, each covering its subpackages too. Required |
| `dtoshape` | in the action packages, an exported struct's `Execute` that doesn't take `(context.Context, I)` and return `(R, error)` or `error`, `I` a struct type declared in an input package and `R` one declared in a result package. Parameters that aren't two, `context.Context` first, are left to `actionshape`. In the input and result packages, a type that holds an interface, empty or not, or a `json.RawMessage` (`jsontext.Value` under encoding/json's v2) at any depth, map keys included, and an import of `net/http` or `database/sql`, either with its subpackages, of an action package, or of a package `forbid` names. Test files aside | `-dtoshape.actions`, `-dtoshape.inputs`, `-dtoshape.results`: comma-separated import paths, each covering its subpackages too. Required. `-dtoshape.forbid`: comma-separated import paths of the module's packages, such as its stores and web, that an input or result package may not import, each covering its subpackages too. Required. `-dtoshape.rawjson`: comma-separated fields, each as `importpath.Type.Field`, that may hold a `json.RawMessage`. A field that isn't there, or holds none, fails the run |
| `intenum` | in the listed packages, an enum (a type with constants of its own) that isn't an integer, and an enum constant whose value is left to the line above or computed from `iota`. Generated and test files aside | `-intenum.packages`: comma-separated import paths, each covering its subpackages too. Required |
| `rawsql` | SQL run on a `database/sql` handle (`Exec*`, `Query*`, `Prepare*`, `Raw`, `Driver`), or through an interface a handle satisfies, outside the listed packages. Generated and test files aside. `Begin` and `BeginTx` are left to `transactions` | `-rawsql.allow`: comma-separated import paths, subpackages not included. Required |
| `txonly` | a write query given anything but a `*sql.Tx`, held as a value, or called outside the listed packages, and the queries type built without its constructor. A write query is a function of the write package that takes its `DBTX` | `-txonly.package`: the write package's import path, subpackages not included. Required. `-txonly.allow`: comma-separated import paths of the packages that may call write queries, subpackages not included. Required. `-txonly.dbtx`, `-txonly.queries`, `-txonly.new`: the names sqlc gives the interface, the queries type and its constructor, if the package uses others (`DBTX`, `Queries`, `New`) |

`cmd/containment` runs them all, as `go tool`, `go run …@version` or `go vet -vettool`, on the packages it is given:

```sh
go run github.com/script-development/go-packages/analyzers/cmd/containment@vX.Y.Z \
  -layers.table=layers.json -environment.allow=example.test/app/internal/config \
  -transactions.allow=example.test/app/internal/vault \
  -actionshape.packages=example.test/app/internal/usecase -intenum.packages=example.test/app/internal \
  -dtoshape.actions=example.test/app/internal/usecase -dtoshape.inputs=example.test/app/internal/input \
  -dtoshape.results=example.test/app/internal/result \
  -dtoshape.forbid=example.test/app/internal/vault,example.test/app/internal/web \
  -rawsql.allow=example.test/app/internal/vault -txonly.package=example.test/app/internal/ledger/writes \
  -txonly.allow=example.test/app/internal/vault ./...
```

`dtoshape` refuses some valid code on purpose. An input or result is a struct value, never a pointer, so an action can't return a nil `*R` for none. A type declared in an input or result package can't be generic, as what a type parameter holds can't be judged, nor an interface. An alias there to a type declared elsewhere is no input or result. An `error` or `fmt.Stringer` field in a result is refused as `any` is. A `json.RawMessage` in an anonymous struct can't be allowed, as `rawjson` names a field of a named type. It reads every type argument, and of a type declared outside the input and result packages what encoding/json sees: exported and embedded fields.

A rule whose required setting is empty fails the run and names the setting. A rule an app doesn't use is turned off by its name, as `-txonly=false`.

A run fails when a path in a setting, such as `-environment.allow`, names no package of the main module of the directory it runs in. That is the whole module, not only the packages given, and whatever the build settings: a package is a directory holding a `.go` file that declares one, build constraints aside, outside `testdata`, directories starting with `.` or `_`, what is below `vendor`, nested modules and `go.mod`'s `ignore` directives. A directory that can't be read fails the run. Under `go vet -vettool` each package is a run of its own, and each fails. But vet caches each package on its own inputs, so a named package deleted while no other package changes can replay a cached pass: a gate runs `containment` standalone.

`analyzers/golangci` registers `actionshape`, `dtoshape`, `intenum`, `rawsql` and `txonly` as golangci-lint module plugins, which report what `containment` reports with the same settings. The check that a path names a package is `containment`'s alone. Build golangci-lint with them, with `golangci-lint custom` and this `.custom-gcl.yml` (the version is the `analyzers/vX.Y.Z` tag's):

```yaml
version: v2.15.0
plugins:
  - module: github.com/script-development/go-packages/analyzers
    import: github.com/script-development/go-packages/analyzers/golangci
    version: vX.Y.Z
```

Each rule is then a linter of its name, its settings keyed by its flags' names, a list as a YAML list. A setting the rule refuses, or doesn't know, fails the run:

```yaml
version: "2"
linters:
  enable: [txonly]
  settings:
    custom:
      txonly:
        type: module
        settings:
          package: example.test/app/internal/ledger/writes
          allow: [example.test/app/internal/vault]
```

`transactions` and `txonly` hold two invariants. `transactions` says where a transaction may begin. `txonly` says what a write query may run on, only a `*sql.Tx`, and where it may be called from. Code can begin its transaction in the right place and still hand a write query the `*sql.DB`: only `txonly` reports that.

`analyzers/fence` lists what a binary's release build links, with `go list -deps`, and names every package that is neither standard, the app's own, nor from a module the app allows at a version its rule admits. A module that an allowed one pulls in must be allowed too. It lists under the release build's settings, which win over the extra `env` it is given, and which must set `CGO_ENABLED` to `0` or `1` and set `GOWORK`: left unset, those two depend on the machine's C compiler and on a `go.work` above the module. Neither `env`, nor the caller's environment, nor a `go env -w` file may change the build graph: `env` naming `GOFLAGS`, `GOOS`, `GOARCH` or another such variable is refused, and the others are dropped. A `GOPROXY` or `GOPRIVATE` set with `go env -w` is dropped with them, so pass one the build needs in `env`.

## pgwire

`pgwire` signs in by SCRAM-SHA-256, or by a cleartext password over TLS. SCRAM prepares the password with SASLprep as Postgres does when the result is ASCII: non-ASCII spaces become spaces, and the characters SASLprep maps to nothing, such as the soft hyphen, are dropped. It hashes the password as it is when it isn't UTF-8, or when that result is empty or holds an ASCII control character, as Postgres does. It also hashes the password as it is when the result isn't ASCII, because the rest of SASLprep, its Unicode normalization included, isn't in this client. Postgres may have prepared such a password differently, so when the server refuses it, the error says that it may need that normalization.

## session

`session` keeps an app's sessions in the `sessions` table Laravel's migration makes. `Options.Dialect` names the database, `sqldialect.Postgres` or `sqldialect.MySQL`; unset, it is Postgres. The app opens the `*sql.DB` with its own driver, so this module requires none.

`Around` saves the session once, at the handler's first `Write`, `WriteHeader` or `Flush`, so the cookie goes out with the headers. A change made to the session after that, later in a stream, is not saved, and a `SignIn` or `End` after it deletes the saved row and saves none in its place, so the visitor is left without a session. If the save fails, the answer is a 500 and `http.NewResponseController(w).Flush()` returns the save's error. A flush the writers between `Around` and the connection can't make is refused with `http.ErrNotSupported` before anything is saved or sent, so the handler can still answer another status and change the session; a writer there from outside this module with `Flush` or `FlushError` is taken at its word, even one that can't reach the connection.

On MySQL, an UPDATE's `RowsAffected` counts the rows it changed, not the rows it matched, unless the DSN sets `clientFoundRows=true`. `session` never reads it when it saves a session it loaded, so a save that changes nothing is never taken for a session that is gone.

`Options.SameSiteLowerCase` writes the SameSite attribute as Laravel does, `samesite=lax` where Go writes `SameSite=Lax`, on the session cookie and on the `XSRF-TOKEN` cookie `m.SetXSRFToken(w, r)` sets, through which `forgery` sets it. The rest of each header stays Go's: Laravel also writes the other attribute names in lower case, in another order, and keeps the domain's leading dot. Unset, nothing changes.

An app that switches from Laravel empties `sessions` at the switch. `session` never loads a row Laravel wrote, as Laravel's cookie isn't one of its own, but `Live` counts such rows until `Prune` ages them out. Emptying the table also signs everyone out once.

## compress and phpjson

`compress` gzips answers as Caddy's encode directive does, and `phpjson` writes JSON as PHP's `json_encode` does with no flags. Each package's doc says what a caller should know: a 304 says `Vary: Accept-Encoding` even where its 200 doesn't, as Caddy's does, and `phpjson` takes valid UTF-8 only.

## validation

`validation` reads a JSON request into a typed Input and answers one that doesn't pass as Laravel 13 does: 422 with `{message, errors}`, the errors keyed by the concrete dotted path (`readings.0.value`) and ordered as Laravel orders them, every explicit key before every key a wildcard expands to. Each field of an Input is a `Field[T]`, which keeps absent, null and a value apart, and carries its rules in Laravel's pipe syntax in a `rules` tag, or in `rules.<value>` for the rule set a `select` field's value chooses. `MustNew` reads the tags once and panics on one it can't hold, so a bad tag stops the program at init. Each rules tag must fix the field's Go type on its own, since a selected set holds only its own rules: `integer` an `int64`, `numeric` a `Number`, `string` a `string`, `boolean` or `boolean:strict` a `bool`, `date` a `Date`, `email` a `string`, `array` a struct or a slice of structs. `in` fixes a `string` only when none of its values is one a number or a bool casts to (numeric text, an empty value, `INF`, `-INF`, `NAN`), because Laravel's `in` passes `1` and `true` for `in:1`; otherwise it stands beside `string`, `integer`, `numeric` or `boolean`. `confirmed` fixes no type: it compares the value by PHP's `===` with the key `<key>_confirmation` beside it, or with the field or top-level key `confirmed:other` names, and puts its error under the field. The rule declares that key, which is neither filled nor in `validated()`; `MustNew` panics on an `other` holding `*` or `%`, a dotted one that names no field, or a second parameter.

`email` is Laravel's plain `email`, which is `email:rfc`: a string of at most 254 bytes, without CR or LF, that egulias/email-validator 4.0.5's `RFCValidation` parses, ported here with the doctrine/lexer 3.0.3 lexer it reads its tokens with. It passes what that parser only warns about, such as a local part past 64 characters, comments, a quoted local part and any domain literal in brackets, and fails text that isn't UTF-8, as a form may send it. A character assigned since Unicode 14.0.0 is unassigned to PCRE2 10.42, so it fails here as in Laravel (`testdata/email-chars.json`). `MustNew` panics on every other variant (`email:strict`, `dns`, `spoof`, `filter`, `filter_unicode`), on a second parameter, and on any other word, which Laravel reads as `rfc`. `testdata/email.json` holds Laravel's answers to its rows, egulias's own test vectors among them with their domains moved to reserved ones.

`distinct` stands only on a list's items (`slots.*.id`), and fails a value that an item's value at the same path equals by PHP's `==`, as Laravel 13.46.0 compares them: `1`, `"1"`, `1.0` and `"01"` are one value, and `null` is `false` and `0` but not `"0"`. An item without the path, or whose value there is an array with items, takes no part. `in_array:other` passes a value that is `===` to a value at `other`, which names a list's items on the Input (`pool.*.code_id`), so `"1"` isn't in `[1]`; its message shows `other` as written while the list has items, else in words (`pool.*.code id`), unless the catalog names it. Neither fixes a type. `MustNew` panics on `distinct:strict` and `distinct:ignore_case`, on `distinct` outside a list's items, and on an `in_array` whose `other` names no list items of the Input, and `MustNewWith` on `distinct` with `Forms`: Laravel compares two uploaded files by their client name and type, which isn't ported. `testdata/stamp-sets.json` holds Laravel's answers.

The rules judge what Laravel's would: the body as `Request::json()` decodes it (a body `json_decode` refuses is an empty input), after the skeleton's `TrimStrings` and `ConvertEmptyStringsToNull`, on PHP's values with PHP's comparisons: `integer` is `filter_var`, `numeric` is `is_numeric` refusing a string that holds a vertical tab or a form feed, `min` and `max` compare a number exactly, as brick/math does, and count a string in code points. Route parameters from a `path` tag are merged over the body untrimmed, as a FormRequest's `prepareForValidation` merges them, and a path that isn't UTF-8 is refused with a 400, as `ValidatePathEncoding` refuses it. The bounds are Laravel's: 511 nested arrays or objects, as `json_decode` takes them, and 20 MiB of keys, each counted with its dotted prefix, past which the answer is 413. The body's size has no bound here unless `MaxBytes` sets one, as Laravel has none of its own: PHP's `post_max_size` is the server's. `MustNewWith` panics on `Forms` without a `MaxBytes` above 0.

The typed Input is filled from what `validated()` returns, with PHP's conversions (`true` and `"+1"` are an `int64` 1, and `1` and `"1"` a `bool` true). A `Number` keeps the text the request wrote, and a `Date` its text and the instant it names, in UTC when it has no offset. An item that no rule of the chosen set judged, and that doesn't fit its Go type, is left absent: the `probe` items `[5, {"label": []}]` pass Laravel and fill two `Reading`s with nothing in them. A list given as a JSON object keeps its items in order, not its keys. A 422's `Refusal.Errors()` is the `errors` value as its Body holds it, for an app that builds its own body around it, as a FormRequest's `failedValidation` may.

The fixtures in `validation/testdata` were recorded once through the HTTP kernel of Laravel 13.46.0 on PHP 8.5.12 with PCRE2 10.42, nesbot/carbon 3.15.2, brick/math 1.0.0 and symfony/http-foundation 8.2.2, by `validation/testdata/recorder`. Every recorded answer is matched byte for byte. To record again, install the recorder's `composer.json` in a copy of its directory beside copies of `catalog-de.json`, which its `de` locale reads, `messages-remarks.json`, which `RemarkRequest::messages()` reads, `app-rules-catalog.json`, which its `fr` locale reads, `app-rules-messages.json`, which `RuleRequest::messages()` reads, and `ledger-catalog.json`, which its `ledger` locale and `LedgerRequest::messages()` read, and run `php -d post_max_size=0 record.php <fixture>...` there, and `php tables.php <trim.json> <dates.json>` for the character sets and the date table. The ledger routes build their tables in an in-memory SQLite database, so `ledger.json` needs PHP's `pdo_sqlite`. `php email.php <email.json> <email-divergent.json> <email-chars.json>` writes the `email` rows, which `record.php` then records, and the characters egulias reads as invalid. `forms.json`, `query.json`, `input.json`, `app-rules.json`, `trim-forms.json` and `stamp-pick-forms.json` need PHP to parse each body and query string, so they are recorded through PHP's own server: run `php -d post_max_size=0 -S 127.0.0.1:8000 server.php` in that copy, and `php post.php http://127.0.0.1:8000 forms.json query.json input.json app-rules.json trim-forms.json stamp-pick-forms.json` beside it. That server is started on 127.0.0.1 and runs with post_max_size=0, which the 20 MiB query rows need, so PHP parses a body of any size before any route runs.

Where it answers differently from Laravel:

- `date` and `after` read `YYYY-M[M]-D[D]`, then `T`, `t` or a space and `hh:mm[:ss[.digits]]`, then `Z`, `z`, `±hh`, `±hh:mm` or `±hhmm`, or `@` and up to 11 digits, rolling a day or an hour over as PHP does; `testdata/dates.json` holds PHP's verdict on 3194 values, and every one this grammar reads, PHP reads alike. Other text PHP's `strtotime` or Carbon may read is no date here: the rows of `testdata/dates-divergent.json` are `slashed date`, `two-digit year`, `month name`, `timezone name`, `timezone abbreviation`, `compact date`, `relative words`, `single-digit hour`, `compact date as a number`, `fractional timestamp`, `numeric string`, `trailing T`, `year with five digits`, `double space before time` and `offset with space`. `after` reads a JSON number as a Unix timestamp up to ±99999999999; past that, Carbon wraps the year or throws, and Laravel answers 500 (`timestamp number past the safe range`).
- `after:` always compares with the field it names. Laravel first tries the name itself as a date, so a field named like one (`today`, a single letter) is compared with that date instead.
- Laravel merges the query string into the input, under the body's keys; here only the body and the route parameters are read, unless `Query` is on. A body that isn't JSON by its `Content-Type` is an empty input, where Laravel would read a form, unless `Forms` is on.
- `Forms` and `Query` hold PHP's limits at their defaults: `max_input_vars` 1000, `arg_separator.input` `&`, `max_input_nesting_level` 64, `upload_max_filesize` 2M, `max_file_uploads` 20 and `max_multipart_body_parts` 1020. An app whose php.ini sets another answers differently. PHP's warning past a limit is taken as logged, as with `display_errors` off; with it on, PHP prints the warning before Laravel's answer.
- `Forms` reads a QUERY body as a PUT one, as Symfony's code does; PHP's own server answers QUERY with 501, so it isn't recorded.
- `TrimStrings` leaves `password`, `password_confirmation` and `current_password` as they are; here they are trimmed like any other key unless `NeverTrim` names them, so `confirmed` passes `password trailing space`, which Laravel refuses, and `password padded on both sides` is filled trimmed.
- `email` holds a domain label with a character that isn't ASCII to 63 bytes in its Punycode form as written. Laravel asks ICU's `idn_to_ascii`, which first maps the label by UTS #46, normalizes it, and leaves a label it finds invalid unchecked, so a label near that bound can answer differently: the rows of `testdata/email-divergent.json` are `label UTS 46 maps from ß to ss`, `label UTS 46 maps from full width`, `label holding a character UTS 46 ignores`, `label holding a character UTS 46 disallows`, `label starting with a combining mark`, `label starting with xn--`, `label split by an ideographic full stop` and `label NFC composes`.
- PCRE's backtrack limit can stop `Str::is` short in Laravel, which then trims the value: `*a*b` doesn't match `a`, 1,000,000 `c` and `b` there, and a `NeverTrim` pattern matches it here.
- A body that can't be read is answered 400, which Laravel never sees.
- A `Catalog` holds no `validation.values`, so `:input` and `:values` show the value itself.
- A custom line nested under its rule by type (`'title' => ['min' => ['string' => …]]`) that lacks the type the rule fails as makes Laravel answer with the array as the message; here the size line applies.
- `Messages` carries no array values, so a message nested by type (`'title.max' => ['string' => …]`) or by rule under its attribute (`'title' => ['max' => …]`) has no form here.
- Laravel fills `:index`, `:position` and `:ordinal-position` inside an item's own key too, so each one in a key under a numeric segment adds that segment's number to its message. Past 16 MiB of such additions the answer is 500, where PHP adds them until its `memory_limit` stops the request with the same 500.
- `bail` reads an item key holding `*`, as Laravel does, as a pattern over every key with a message, so what it compares grows with the square of such keys. Past 1 GiB of pattern and key bytes compared the answer is 500, where PHP compares them until its `max_execution_time` stops the request.
- An app rule's FormRequest messages keyed by its class (`note.App\Rules\MaxBytes`), which Laravel reads before `note`, have no form here, and neither do an implicit rule (`$implicit = true`) or a `Key` naming a line of Laravel's own that this package doesn't carry, which prints as `validation.<Key>` unless the `Catalog` holds it.

`MustNewWith` takes `Options` beside the `Policy`: what an app sets up in its own Laravel, each setting keeping the answer that app's Laravel gives. The zero `Options` is `MustNew`'s. `StopOnFirstFailure` is a FormRequest's `#[StopOnFirstFailure]`: once an attribute has a message, no attribute after it in Laravel's order is judged. `Catalog` holds one locale's lines, as `lang/<locale>/validation.php` and `<locale>.json` hold them: `Lines` by validation.php's keys (`required`, `min.string`), `Attributes` and `Custom` as `Arr::dot` flattens `attributes` and `custom`, in the file's order, and `MoreError` and `MoreErrors` for the summary's "(and :count more error)" and "(and :count more errors)". A line the catalog lacks is Laravel's English one, as with `fallback_locale` `en`. A message is the custom line for the attribute and rule, for `min` and `max` the typed one first (`title.min.string`, then `title.min`), else the rule's line; an attribute shows its catalog name in `:attribute` and in `after`'s `:date`, else its key as before. A key equal to the one looked up wins, then the first pattern in order, where each `*` matches one segment in an attribute name and any text, dots included, in a custom key, as Laravel's two matchers do. An item key holding `.` or `*` takes the custom line typed `string`, whatever its rules, as Laravel finds none under that name. `MustNewWith` panics on what Laravel takes but can't answer with: a text `""` or `"0"`, which Laravel prints as its key or skips; text that isn't UTF-8; a key given twice; a custom key after a pattern that matches it, where Laravel's choice turns on whether the file nests the line (give the exact key first); and a summary line with the plural syntax of `trans_choice` (`|`, or a leading `{` or `[`).

`Messages` holds a FormRequest's `messages()` in its order, and a message found there comes before the `Catalog`'s lines. A rule's message is looked up as `contact.max`, then `max`, then `contact`, and for each the first key in order that equals it, or whose each `*` matches one segment, wins: a pattern before an exact key comes first. A key named like a rule (`date`) is both: the `date` rule's message for every attribute, and the message for each other rule of the `date` attribute. A message isn't typed, so `contact.max` applies whatever the value is counted as, and it takes the same placeholders as a catalog line. `""` and `"0"` are messages as they stand, and only the summary lines go through `trans_choice`, so a message may hold `|`, `{` or `[`. `MustNewWith` panics on text that isn't UTF-8 and on a key given twice.

`Forms` also reads a body whose `Content-Type` is `application/x-www-form-urlencoded` or `multipart/form-data`, sent by POST, PUT, PATCH, DELETE or QUERY, as PHP parses it into `$_POST` and `$_FILES` and Laravel reads them, after the same middleware: each name mangled as PHP mangles it (`a.b` and `a b` are `a_b`), the last of two values with one name kept, `x[]` a list and `y[k]` an object, every value a string, kept byte for byte whether it is UTF-8 or not. A form post and its JSON twin, whose values are those strings, get the same answer. A file part takes its key unless the input holds a value there that isn't blank. Every rule but `required`, `nullable` and `sometimes` refuses a file, `min` and `max` read its size in kilobytes, and one that failed to upload gets "The x failed to upload." under a size rule or an implicit one, so no field is filled from a file; a part with no file chosen isn't there at all. A 422 whose body would hold text that isn't UTF-8, such as a key of the request's, is a 500, as `json_encode` fails on it in Laravel. `testdata/forms.json` holds Laravel's answers to the form rows and their twins.

A browser sends a form post cross-site without a preflight, where it sends a JSON body only after one, so a route with `Forms` on goes behind `forgery.Check`. With `KnownFields`, an Input that takes forms declares `_token`, and `_method` where a form sets it, or each is refused with `missing`.

`NeverTrim` holds `TrimStrings`' except list, whose keys keep their strings untrimmed: Laravel's skeleton holds `password`, `password_confirmation` and `current_password`, and unset, every string is trimmed. Each is a `Str::is` pattern on the dotted key, so `password` doesn't match `items.0.password`, and `*` matches any text, dots included (`items.*.password`). A key that isn't UTF-8, which only a form can send, matches only `*`. An empty string still becomes null, and a string of only spaces is blank: `required` refuses it and the other rules skip it, as Laravel's do. `testdata/never-trim.json` holds Laravel's answers with the skeleton's list, and `testdata/trim-forms.json` its answers to form bodies with `trimform.*` beside it. `MustNewWith` panics on a pattern that isn't UTF-8, which PHP warns on against every other key.

`Query` also reads the query string, as PHP parses it into `$_GET`, under the body, as Laravel's `input()` joins them: a top-level key the body holds keeps the body's value whole, even null or an empty string the middleware made null, and the query fills only the keys the body lacks. Route parameters are merged over both, and a file part takes its key only where neither holds a value that isn't blank. The query goes through the same middleware, under the same `NeverTrim`, and its keys count toward the same 20 MiB. PHP parses it as it parses a form, but splits it only on `&`, skips empty pieces, and keeps the first 1000 pieces, where a form keeps 1001. On a GET, a body that isn't JSON is not read, and the query is the whole input. With `KnownFields` and `Query` on together, a query key the Input doesn't declare, such as `?page=2` or a cache-buster, is refused with `missing` (`query known entries undeclared query key`). `testdata/query.json` holds Laravel's answers.

`Rules` are the app's own rules, which tags name beside the built-in ones (`rules:"required|string|max_bytes:72|max:64"`) and which run at their place among them, as Laravel runs a class implementing `ValidationRule` in an attribute's rules. `Name` is the snake case of the class's basename (`MaxBytes` is `max_bytes`); `Params` names the parameters a tag gives after a colon, as the class takes them in its constructor; `Check(attribute, value, params)` is `validate()`, with the dotted key and the value as PHP holds it (nil, a `bool`, an `int64`, a `float64`, a `string`, an `[]any` of an array's values, or an `Upload` for a form's file), and returning false is `$fail('validation.<Key>')->translate([...])`. A rule is never implicit: it is skipped on an absent field, on null under `nullable`, and on a string that trims to empty, and `bail` and `StopOnFirstFailure` treat it as a built-in. Its message is a FormRequest message under `<attribute>`, then `<attribute>.<Name>` (not read for a file), as it is; else its line under `Key` (by default `Name`) in the `Catalog`, else Laravel's English one, else `validation.<Key>`, with each parameter filled as `:max`, `:Max` and `:MAX`, and then `:attribute` and the rest as for a built-in. The `Catalog`'s custom lines aren't read for it, as Laravel doesn't read them for a rule object. With `ByName`, a rule stands for the one Laravel holds by that name in a rule string, and its message is found as a built-in's is; only `regex`, `exists` and `unique` are held, because Laravel's other string rules each bring an implicit, dependent, size or file behaviour of their own. `regex`'s pattern is the rest of the tag, commas included. `exists` and `unique` get the tag's comma-separated parameters as they are (`unique:users,email,7,id`), and the app runs the query: the package ships none, so a guessed column, `NULL`, `[field]`, extra conditions and an array's distinct count are the app's to read as Laravel does, and its database's comparisons decide. As Laravel does, each is skipped on an attribute that already has a message, except one under an item key holding `.` or `*`, which Laravel looks up under a placeholder that no message is under. `CheckContext(ctx, call)` stands in place of `Check` for a rule that reads beyond its value: `ctx` is the request's, and `call` holds the attribute, value and parameters, and `Data`, the input as a `DataAwareRule`'s `setData` gets it, whose `Get` reads a dotted key and finds nothing through a segment holding `*`, as Laravel's data keeps such a key under a placeholder. An error from it, a database that can't be reached, is Laravel's exception: no rule runs after it, and `Decode` answers 500 with `{"message": "Server Error"}` and the error in the `Refusal`'s `Err`. `MustNewWith` panics on a name that isn't snake case or is the package's own, a rule given twice or with neither or both of `Check` and `CheckContext`, a tag with the wrong count of parameters or one that isn't ASCII, a `Key` whose line Laravel holds as an array, an empty pattern, `exists` or `unique` without a table, with a `"` or a `\` in their parameters, which Laravel's `str_getcsv` would take away, and `unique` with a `*` in its parameters, which Laravel fills with the item's keys. An app rule fixes no Go type, so a field still needs a rule that does. A `Check` runs concurrently, and a panic in it isn't recovered: Laravel answers 500 for an exception thrown in `validate()`, and the app's own recovery answers here. `testdata/app-rules.json` holds Laravel's answers for a byte-length rule, a UTF-8 rule and `regex`. `testdata/ledger.json` holds its answers for `exists` and `unique` on fixed SQLite tables, one with an ignored id, for a `DataAwareRule` that reads the item beside it, and for a query that fails, in English and in a locale built from `testdata/ledger-catalog.json`.

`Decoder.Input` reads one input before `Decode`, as `$request->input($name)` reads it once the global middleware has run, for a route middleware that runs before the FormRequest validates, such as a named limiter's key: the body and the query as the Decoder reads them, under its `NeverTrim`, without route parameters or files. The name is `data_get`'s: dots nest, `*` gives an array, `{first}` and `{last}` the first and last value, and `\*`, `\{first}` and `\{last}` the literal key. It returns PHP's string cast, and `get_debug_type`'s name for the value (`"null"` for a missing key): a value that isn't a string is cast, not `""`, so `5` and `true` key Laravel's limiter buckets `"5"` and `"1"`; null, a missing key and an array are `""`, and a caller tells an array, on which Laravel's limiter answers 500, by its type `"array"`. `Input` answers `Decode`'s refusal where Laravel's global middleware refuses (a path that isn't UTF-8, `MaxBytes`, 20 MiB of keys) or the body can't be read, and Laravel's 500 where `{first}` or `{last}` meets a value that isn't an array. It puts back what it read, so the `Decode` that follows reads and parses the body again. `testdata/input.json` holds Laravel's answers.

A `Policy` turns a stricter behaviour on for one Input, and the zero `Policy` is Laravel's. Each setting only adds refusals to Laravel's: under each alone, and `AllowDateOnly` with `ISODates`, no recorded row that Laravel refuses passes, and the rows named below are the only answers it changes. A consumer that turns one on records it as a contract change.

- `MaxBytes` answers a body longer than it with Laravel's 413 for `post_max_size`, by the body's `Content-Length` and by the bytes read, before anything is parsed; `max-bytes.json` is recorded with `post_max_size=1K`. At 4 KiB it changes `entries/keys at the bound`, `entries/keys one byte past the bound`, `entries/nested keys past the bound by their prefixes` and `entries/nested keys within the bound`.
- `ISODates` takes a date only as `YYYY-MM-DD[T ]hh:mm:ss[.f{1,9}][Z|±hh:mm]`, a real date and time with an offset of at most 23:59, in UTC when it has none, and gives anything else the date rule's message. `after` keeps Laravel's whole seconds. Laravel has no equivalent to record, so its own rows are in `TestISODates`. It changes every row of `rounds.json` but `rounds/empty object`, `rounds/datetimes a second apart`, `rounds/datetimes equal`, `rounds/fractions in the same second`, `rounds/fractions reversed in the same second`, `rounds/fraction into the next second`, `rounds/nanoseconds`, `rounds/offsets ordered by instant`, `rounds/offsets ordered by instant reversed`, `rounds/negative offset`, `rounds/february 31 and 32`, `rounds/hour 25`, `rounds/minute 60`, `rounds/year 0000`, `rounds/timestamp numbers`, `rounds/timestamp numbers reversed`, `rounds/negative fraction number`, `rounds/fraction numbers`, `rounds/empty strings` and `rounds/comma fraction`.
- `AllowDateOnly`, with `ISODates`, also takes a real date `YYYY-MM-DD`; `MustNew` panics on it without `ISODates`. A date-only value is midnight UTC, the app's zone as this package reads every value without an offset (Laravel's default), and `after` compares it by the instant, so a full timestamp's offset and a DST change are read through that instant. With it, every recorded row comes back to Laravel's answer except `rounds/offset without colon`, `rounds/offset hours only`, `rounds/lowercase t and z`, `rounds/minutes only`, `rounds/single-digit month and day`, `rounds/hour 24`, `rounds/second 60`, `rounds/timestamps`, `rounds/negative timestamp`, `rounds/date with offset only` and `rounds/time without seconds and offset`, which `ISODates` still changes.
- `PlainText` refuses any character of Unicode's categories C, Zl and Zp in a field with the `string` rule, as `not_regex:/[\p{C}\p{Zl}\p{Zp}]/u` after its rules does in `plain.json`. Go's Unicode is 17.0.0 where PCRE2 10.42's is 14.0.0, so a character assigned since, such as U+1F6DC, is unassigned (`Cn`) to PHP and allowed here. It changes `entries/sample label true`, `entries/sample label false`, `entries/sample label list of 129`, `entries/sample label object`, `entries/sample label nul inside`, `entries/sample group true`, `entries/sample group object`, `entries/sample bay false`, `entries/sample bay empty list`, `entries/sample bay list`, `entries/sample bay list of 65`, `entries/sample bay object`, `entries/sample readings item label holding an object`, `entries/json raw DEL in a string`, `entries/json raw U+2028 in a string`, `entries/every sample error`, `entries/every probe error`, `confirmed/pin list against the same list`, `confirmed/pin list against another list`, `confirmed/pin object against its keys reordered`, `confirmed/pin object against equal values under its keys reordered`, `confirmed/pin object against another key`, `confirmed/pin list of an integer against a list of its text`, `confirmed/pin list against a longer list`, `confirmed/pin true against false`, `confirmed/tag null without tag_repeat` and `confirmed/tag null against tag_repeat`.
- `KnownFields` refuses each key, at any depth, that the Input type declares in none of its rule sets, whatever it holds, null and empty included, with "The x field must be missing.", as `missing` on that key after the declared rules does in `known.json`. It changes `entries/sample readings item list`, `entries/sample readings item with extra fields`, `entries/probe readings unvalidated items`, `entries/probe mark list`, `entries/probe mark extra field`, `entries/json true`, `entries/json number`, `entries/json float`, `entries/json string`, `entries/json list`, `entries/json list of strings`, `entries/json deep but valid`, `entries/json depth 511 echoed`, `entries/keys at the bound`, `entries/nested keys within the bound`, `crates/body list`, `crates/body other fields`, `confirmed/tag with only tag_confirmation` and `confirmed/keys item confirmation at the top`.

## throttle

`throttle` limits requests per minute as Laravel 13's `throttle:N,1` does, in memory, for one process. One `Limiter` serves the whole app, and `PerMinute(n)` guards a route with it. The counter is keyed by the signed-in user's id, else by the client IP, never by the route, so the routes share each client's counter and each compares it with its own limit: after 10 calls, a route of 10 refuses while a route of 60 passes. A refused request isn't counted. A window starts at the first counted request and ends at that request's whole second plus 60 seconds, as Laravel's file and database cache stores end it, so `Retry-After` is never below 1.

An answer that passes carries `X-RateLimit-Limit` and `X-RateLimit-Remaining`. A refusal is a 429 with `{"message": "Too Many Attempts."}` in Laravel's bytes, `X-RateLimit-Limit`, `X-RateLimit-Remaining`, `Retry-After`, and also `X-RateLimit-Reset`, the Unix time the window ends, as Laravel sends it. `testdata/throttle.json` was recorded through the HTTP kernel of Laravel 13.44.1 on PHP 8.5.12 with the file cache store, by `throttle/testdata/recorder`. To record again, install its `composer.json` in a copy of its directory and run `php record.php <fixture>` there.

The app says who the client is. `ClientIP` is required: it reads the header the app's edge proxy overwrites on every request, never the leftmost `X-Forwarded-For`, which a client writes. `User` returns the signed-in user's id; without it every request is a guest. A `session.From` is nil when no `Around` wraps the request, so the session has to be loaded outside the throttle for a user to be counted by id:

```go
limiter, err := throttle.New(ctx, throttle.Options{
	User: func(r *http.Request) (string, bool) {
		if s := session.From(r); s != nil {
			id, ok := s.UserID()
			return strconv.FormatInt(id, 10), ok
		}
		return "", false
	},
	ClientIP: func(r *http.Request) string {
		if ip := r.Header.Get("X-Real-IP"); ip != "" {
			return ip
		}
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		return host
	},
})
```

The app decides whether authentication runs outside the throttle or inside it. Put it outside, as Laravel does: its `auth` runs first whatever order a route declares, so a guest it refuses isn't counted, as in `requireUser(limiter.PerMinute(10)(h))`. With `limiter.PerMinute(10)(requireUser(h))`, each refused guest counts against its IP.

The counters expire on a timer until `ctx` is done, with or without traffic: a client that never returns is dropped within about two minutes. Memory follows the distinct keys counted in the last two minutes, with no bound of its own, and the app's `ClientIP` decides how far one client can spread itself over keys. `X-RateLimit-Remaining` is the count right after the request's own, where Laravel reads it once the handler has run, so it can miss what concurrent requests counted meanwhile.

Not ported: a route's domain in the key (routes on different hosts share a client's counter), named limiters, the `N|M` guest and user limits, windows other than a minute, a limit below 1 (`PerMinute` panics; Laravel's `throttle:0` lets one request a window through), and the headers of throttles stacked on one route: each counts the request, as Laravel's do, and the inner one's headers win, where Laravel keeps the smaller `Remaining`. Guard a route with one throttle.

## oauthclient

A `Guard` authenticates an API request by its bearer token, for a client with no browser session: `Check` says who a token belongs to.

The guard asks the server's `/api/user` with the token, follows no redirect, and gives up after `Timeout` (2 s when zero or less). A 200 carrying a user gives that user. A 401 or 403 gives `ErrRefused`, and any other answer, or none, `ErrUnavailable`. A token that is empty, longer than 4096 bytes, or holds a byte outside printable ASCII is refused without asking.

A 200 is cached for `TTL`, at most 60 s, counted from when the question was sent. A hit never extends it, and no failure is cached. The cache is keyed by the token's full SHA-256 and holds at most `MaxEntries` (10 000 when zero or less) tokens; one it can't hold is asked about each time. A token revoked within the TTL can be served from the cache until its entry expires. The log names a token only by its `Fingerprint`.

`StillGrants`, `FetchUser` and the guard send each GET to the authorization server once. A connection that closes before the answer, even an idle one the server shut just as it was reused, ends that call like any other failure: `StillGrants` lets the user through, the guard's `Check` gives `ErrUnavailable`, and `FetchUser` fails.

## spa

`spa` serves a Vite build as Laravel serves one. `New` reads Vite's manifest once, and fails if it is missing or unreadable, if an entry isn't in it, or if a file it names isn't in the build. The shell template gets the entries' tags as `.Tags`: each entry's stylesheets and those of the chunks it imports, the entry itself, then a `modulepreload` for each chunk it imports, as Vite's backend integration guide lists them. Their URLs come from the manifest and `Base` alone.

The `Server` is the router's fallback. A GET or HEAD for a file of the build gets the file. A file the manifest names is cached for a year as `immutable` when `Hashed` says its name carries a hash of its content. No name proves that, so only the app answers, from its build's configuration. A build on Vite's default `[name]-[hash]` names sets `Hashed: func(string) bool { return true }`. A build with custom output names answers per file, or leaves `Hashed` nil, and then every file gets `no-cache`. So does every file the manifest doesn't name, the shell and the error pages. A path under an excluded prefix, such as `api` or `auth`, matched by whole segments, gets the app's own `APIError` and never the shell. Any other GET gets the shell, except a file the manifest names that is gone, or a path under `Base` and `AssetsDir` that names no file: each gets the 404 page, because a module script or stylesheet must not receive the shell's HTML. Another method gets 405. `Error` answers a status with the page `Pages` holds under its number, or through `APIError` on an excluded path. `Recover` answers a panic with the 500 page and gives the panic to `Report`, never to the client. A handler that had already started its answer has its connection aborted instead.

With `Nonce`, each page gets 16 random bytes in base64url, added to the CSP's `script-src` and `script-src-elem` and put on every tag in `.Tags`. Every other byte of the CSP is sent as the app wrote it. The app's own scripts write `nonce="{{.Nonce}}"`. A page holding a `<script` start tag without a `nonce` attribute equal to it, read as HTML reads attributes, even inside an HTML comment that the app passes in as `template.HTML`, is answered 500. A `<script` in the template's own text inside an HTML comment never reaches the page, because `html/template` drops comments.

It refuses some valid setups. Assets must be on the app's own origin, since `Base` is a path. An `integrity` in the manifest is ignored. Vite's dev server isn't supported. With `Nonce`, the CSP needs a `script-src`. A directory is never listed. Give a directory as `os.OpenRoot(dir).FS()`, because `os.DirFS` follows a symlink out of it.

## forgery

`forgery.Check(m, next)` refuses a forged write as Laravel 13's `PreventRequestForgery` does, on the routes an app wraps in it, inside the session's `m.Around`. A request passes when its method is GET, HEAD or OPTIONS, when `Sec-Fetch-Site` is `same-origin`, or when it carries the session's token: `_token` from the form body, else from the query string, then `X-CSRF-TOKEN` when that is empty or `0`, and `X-XSRF-TOKEN`, equal to the `XSRF-TOKEN` cookie, only when both are. `_token` is trimmed and an empty one taken as absent, as the global `TrimStrings` and `ConvertEmptyStringsToNull` do before the check; the headers are read as sent, as Laravel reads them. Any other request is answered 419 with Laravel's `{"message": "CSRF token mismatch."}`. `forgery.CheckWith(m, forgery.Options{Message: "Page expired."}, next)` answers with an app's own message instead, as Laravel's handler writes it for an app that maps `TokenMismatchException` to that message: pretty-printed, `/` unescaped, non-ASCII as `\u` escapes. Two cases differ from Laravel: an empty `Message` keeps `CSRF token mismatch.`, where Laravel sends `""`, and a `Message` that isn't valid UTF-8 panics in `CheckWith`, where Laravel answers every refusal with a 500. A refusal echoes no CSRF token, XSRF value or `Authorization` value it was sent; the session cookie is refreshed on every answer by session's `Around`, as Laravel's `StartSession` does. A request that passes gets the `XSRF-TOKEN` cookie for the session's token as it stands after the handler, a sign-in included, under the session cookie's attributes but readable by scripts. A flush sets `XSRF-TOKEN` first, so a sign-in or a logout later in a stream isn't reflected in it; a flush refused as `session`'s is sets nothing. A request with no session on it, as when `Check` sits outside `Around`, is answered 500.

Placement is the app's: a route left out is never checked.

| Route | Handler | Checked |
|---|---|---|
| `GET /` | `m.Around(forgery.Check(m, page))` | never refused; sets `XSRF-TOKEN` |
| `POST /orders` | `m.Around(forgery.Check(m, orders))` | yes |
| `POST /logout` | `m.Around(logout)` | no: exempt |
| `POST /api/orders` | the bearer guard around `apiOrders` | no: a bearer route, outside `Check` and `Around` |

`testdata/matrix.json` holds Laravel's answer to each token state (none, right or wrong, in `_token`, `X-CSRF-TOKEN` or `X-XSRF-TOKEN`) by each `Sec-Fetch-Site` value and its absence by `Origin` same, other or absent, `testdata/edges.json` its answers to methods, precedence, carriers, trimming and bearer requests, and `testdata/samesite.json` its `Set-Cookie` headers for a first visit, value and expiry masked. All three were recorded once through the HTTP kernel of Laravel 13.44.1 on PHP 8.5.12 with symfony/http-foundation 8.2.0, by `forgery/testdata/recorder`, and are matched on the status, the body and its type, and the cookie's attributes, or its SameSite attribute byte for byte. To record again, install the recorder's `composer.json` in a copy of its directory and run `php record.php matrix.json edges.json samesite.json` there. `Origin` changes no answer, and isn't read here either.

Where it answers differently from Laravel:

- A request with no session cookie, whose first `Authorization` header has the scheme `Bearer` in any case, isn't checked and gets no `XSRF-TOKEN` cookie: it is left to the bearer guard. Laravel checks it (`bearer without the session cookie, no token`, `bearer without the session cookie, same-origin`). A request that carries the session cookie is checked, whatever else it carries.
- A refusal is always the JSON 419. Laravel answers a request that doesn't expect JSON with its HTML "Page Expired" page (`html no token`, `html browser accept no token`).
- A `_token` in a JSON body isn't read (`right _token in a JSON body`, `wrong _token in a JSON body before right X-CSRF-TOKEN`).
- A reading method written in lowercase, such as `get`, is checked. Laravel upper-cases it.
- A repeated header is joined with `, `, as PHP sees it behind a FastCGI proxy, so `Sec-Fetch-Site: same-origin` given twice doesn't pass. This is inferred, not recorded: the recorder's kernel takes each header once.
- `X-XSRF-TOKEN` passes only as the cookie's value, byte for byte. Laravel's decryption skips characters outside base64's alphabet, so it passes a right value with others around it (`NBSP-padded X-XSRF-TOKEN`).
- A urlencoded body past 10 MiB, Go's bound for a form, isn't read for `_token`.
- A multipart body past 32 MiB, Go's memory bound for a multipart form, isn't read for `_token`: a larger upload sends `X-CSRF-TOKEN`.
- `_token` given as an array, as `_token[]`, refuses the request even when a plain `_token` comes after it, where PHP keeps whichever came last.

## schedule

`schedule` runs an app's weekly jobs inside its binary, so no cron container or worker is needed. A job is declared with `Weekly(day, hour, minute, loc)`, `loc` from `time.LoadLocation`, so the binary needs the zone data, from the system or by importing `time/tzdata`.

Each run serves a slot, the occurrence it is for, read from the clock and never from the process's start. The store keeps each job's last succeeded slot, and a job is due when its latest slot is later. Slots missed while nothing ran are run once, as the latest, and one log line counts the skipped ones. A job with no record runs once, for its latest slot, and replays nothing. A wall time in a daylight-saving gap runs at the gap's end, and one in a fold runs once, at its first occurrence. A runner reads the clock at least once a minute, so a step of the wall clock or a suspend delays a slot by at most that.

Every run, scheduled, at start or by `RunNow`, takes the job's ownership through the `Store`, reads the last succeeded slot, skips if its slot isn't later, runs the job, records the success and releases. No second run of a job starts while a live holder has its ownership, within a process or across processes. In one process, a slot that comes due while its job runs is skipped and logged, and runs once the job ends. Across processes, an acquire that a live holder refuses is skipped and logged, and tried again a minute later. When a holder's ownership is lost while its job runs, the job's context is canceled as soon as the store reports the loss, and its success write is refused. A holder learns of its loss later than the store does, so a peer may start the job before then, and a job that ignores its context can still overlap its successor until it returns. Each run is logged with its job, slot, start, duration and outcome. A failed run's error, and a recovered panic's value and stack, are logged as they are, so a job that puts personal data in either puts it in the app's log. A run that fails, panics or can't record its success is retried after 1 minute, then 2, 4 and so on, doubling up to 1 hour between tries, each through the same steps, until it succeeds or a later slot comes due, which starts the count over.

`Stop(ctx)` starts no run after it is called and waits for the running ones until `ctx` ends. Then a running job sees its context canceled, and `Stop` returns `ctx.Err()` while the job may still be finishing.

**A job must be idempotent per slot**, whatever the store guarantees: a job whose success can't be recorded runs again for the same slot. Key its effects on the slot, so the second run finds them in place:

```go
Run: func(ctx context.Context, slot time.Time, _ int64) error {
	_, err := db.ExecContext(ctx, "INSERT INTO digests (slot) VALUES ($1) ON CONFLICT (slot) DO NOTHING", slot)
	return err
},
```

Each run also gets its acquisition's fencing token, which rises per job. A write made conditional on it, in the same transaction as the job's effects, refuses a holder that lost its ownership once a later holder has written, so the effects of two overlapping runs never double:

```go
Run: func(ctx context.Context, slot time.Time, token int64) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, "UPDATE fences SET token = $1 WHERE job = 'digest' AND token <= $1", token)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return errors.New("a later holder has written")
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO digests (slot) VALUES ($1) ON CONFLICT (slot) DO NOTHING", slot); err != nil {
		return err
	}
	return tx.Commit()
},
```

The package holds no database store. A `Store` hands out ownership that ends when its holder's process or connection dies, with a fencing token higher than any earlier acquisition of the job got. A `Hold`'s `Lost` is closed once the store knows the ownership has ended, and its `RecordSuccess` fails from then on. One shape on Postgres, a sketch that is untested here:

- `Acquire` takes a dedicated `*sql.Conn` and runs `SELECT pg_try_advisory_lock($1)` on it, with a key the app reserves for the job. A session-level advisory lock is held until it is released or the session ends. On `false`, a live holder has it. Holding the lock, it takes the token from a counter row on the same connection: `INSERT INTO schedule_tokens (job, token) VALUES ($1, 1) ON CONFLICT (job) DO UPDATE SET token = schedule_tokens.token + 1 RETURNING token`.
- The store notices a loss only through the connection's next failed read, so it runs one, such as `SELECT 1`, every few seconds while the lock is held, and closes `Lost` when it fails.
- `LastSuccess` and `RecordSuccess` run on that same connection, so once the session has ended, the lock with it, they write nothing.
- `Release` runs `pg_advisory_unlock($1)` and gives the connection back with `Close`. When the unlock fails, `Close` isn't enough, as it returns the connection to the pool with the lock still held. It runs `conn.Raw` with a function that returns `driver.ErrBadConn` instead, so database/sql discards the connection, which ends the session and its lock.

## Versions

Releases are tags on `main`, `vX.Y.Z` for the root module and `analyzers/vX.Y.Z` for the analyzers. Depend on a tagged version, never on a pseudo-version or through a `replace`. To change this module and an app together, use a local `go.work`, which `.gitignore` keeps out of the repo.

## The gate

`scripts/gate.sh` runs gofmt, `go vet`, staticcheck, `go test -race`, and the check that `go.mod` requires and replaces nothing. In the analyzers module it runs the same, and checks that `go.mod` requires `golang.org/x/tools` and `github.com/golangci/plugin-module-register` alone, that nothing is imported from outside those, `x/mod` and `x/sync`, and that only `analyzers/golangci` links the plugin register. It then builds golangci-lint v2.15.0 with the plugins, and checks that each plugin reports through it exactly the `// want` lines of its rule's testdata, as `containment` does. In `internal/mysqltest`, a module of its own, it runs the same, and checks that `go.mod` requires the root module and `github.com/go-sql-driver/mysql` alone and replaces only the root module, with `../..`, and that nothing is imported from outside those and `filippo.io/edwards25519`. CI runs it on every pull request and every push to `main`.

`pgwire`'s tests need a Postgres at `PGWIRE_TEST_URL`, as a role that may create roles, started with `pgwire/testdata/pg_hba.conf` as its `hba_file`. Without one they skip, unless `CI` is set: then they fail. CI starts a Postgres 17 for them, and `pgwire/testdata/tlscert` says how to start one with TLS.

`internal/mysqltest` runs `session`'s tests on a MySQL at `MYSQL_TEST_DSN`, in the driver's DSN form, as a user that may create databases. Without one they skip, unless `CI` is set: then they fail. CI starts a MySQL 8.4.13 for them.

## License

MIT. See [LICENSE](LICENSE).
