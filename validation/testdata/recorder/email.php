<?php

// Writes the rows of email.json and email-divergent.json, which record.php then records, and
// email-chars.json, the characters EmailLexer reads as invalid by PCRE2's Unicode tables.

[, $emailFile, $divergentFile, $charsFile] = $argv;

$flags = JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE | JSON_THROW_ON_ERROR;
$rows = [];
$row = function (string $name, array $body) use (&$rows, $flags) {
    $rows[] = ['name' => $name, 'path' => '/api/emails', 'body' => json_encode($body, $flags)];
};
$address = fn (string $name, $value) => $row($name, ['address' => $value]);

// egulias/email-validator 4.0.5's RFCValidation test vectors, each domain moved to a reserved one.
$vectors = [
    "â@example.test",
    "sample@example.test",
    "example@example.co.test",
    "first_last@example.test",
    "sam'ple@example.test",
    "sam\\ ple@example.test",
    "example((example))@fakedfake.co.test",
    "sample+a@example.test",
    "exampl=e@example.test",
    "инфо@письмо.test",
    "\"username\"@example.test",
    "\"user,name\"@example.test",
    "\"user name\"@example.test",
    "\"user@name\"@example.test",
    "\"user\\\"name\"@example.test",
    "\"\\a\"@example.test",
    "\"test\\ test\"@example.test",
    "\"\"@example.test",
    "\"\\\"\"@example.test",
    "bücher@grüße.test",
    "1500111@пример-тест.test",
    "example@ъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъ.test",
    "a5aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa@example.test",
    "example@example",
    "example @invalid.example.test",
    "example(examplecomment)@invalid.example.test",
    "\"\x09\"@invalid.example.test",
    "\"\x0d\"@invalid.example.test",
    "\"example\"@invalid.example.test",
    "too_long_localpart_too_long_localpart_too_long_localpart_too_long_localpart@invalid.example.test",
    "user  name@example.test",
    "user   name@example.test",
    "example.@example.co.test",
    "example@example@example.co.test",
    "(test_exampel@example.test",
    "example(example]example@example.co.test",
    ".example@invalid",
    "ex\\ample@invalid",
    "user name@example.test",
    "usern,ame@example.test",
    "user[na]me@example.test",
    "\"\"\"@example.test",
    "\"\\\"@example.test",
    "\"test\"test@example.test",
    "\"test\"\"test\"@example.test",
    "\"test\".\"test\"@example.test",
    "\"test\".test@example.test",
    "\"test\"\x00@example.test",
    "\"test\\\"@example.test",
    "\\r\\ntest@example.test",
    "\\r\\n test@example.test",
    "\\r\\n \\r\\ntest@example.test",
    "\\r\\n \\r\\n test@example.test",
    "test;123@foobar.test",
    "examp║le@example.test",
    "example@invalid-.domain.test",
    "example@-invalid.test",
    "0",
    "@example.co.test",
    "example..example@example.co.test",
    "<example_example>@example.test",
    "(example@invalid",
    "\"example@invalid",
    "exa\"mple@invalid",
    "comment)example@invalid",
    "example(comment))@invalid",
    "exampl\x0ae@example.co.test",
    "exampl\x09e@example.co.test",
    "exam\x0dple@example.co.test",
    "example@invalid",
    "example@faked(fake).co.test",
    "validipv6@[IPv6:2001:db8:1ff::a0b:dbd0]",
    "validipv4@[192.0.2.0]",
    "validipv4@192.0.2.0",
    "withhyphen@domain-exam.test",
    "valid_long_domain@71846jnrsoj91yfhc18rkbrf90ue3onl8y46js38kae8inz0t1.5a-xdycuau.na49.le.example.test",
    "test@example.test test",
    "test_exampel@example.test]",
    "example@inva\\lid",
    "example@invalid\\",
    "example@invalid.",
    "example@[192.0.2.1]X",
    "example@[192.0.2.1]\x0d\x0a",
    "user@[192.0.2.1]>\x0d\x0aRSET\x0d\x0aMAIL FROM:<spoofed@victim.test>\x0d\x0aRCPT TO:<attacker@evil.test>\x0d\x0aDATA\x0d\x0aSubject: smuggled through the tail\x0d\x0aFrom: ceo@victim.test\x0d\x0aTo: attacker@evil.test\x0d\x0a\x0d\x0abody written by the attacker\x0d\x0a.\x0d\x0aNOOP",
    "username@ example . test",
    "username@ example.test",
    "example@(fake].test",
    "example@(fake.test",
    "username@example,test",
    "test@example.test \\r\\n",
    "test@example.test \\r\\n ",
    "test@example.test \\r\\n \\r\\n",
    "test@example.test \\r\\n\\r\\n",
    "test@example.test  \\r\\n\\r\\n ",
    "test@exam/ple.test",
    "test@foo;bar.test",
    "test@example..test",
    "test@examp'le.test",
    "email.email@invalid.\"",
    "test@invalid>",
    "test@invalid<",
    "test@invalid{",
    "username@examp,le.test",
    "test@ ",
    "invalidipv4@[192.\\0.2.0]",
    "test@example.test []",
    "test@example.test. []",
    "test@test. example.test",
    "example@toolonglocalparttoolonglocalparttoolonglocalparttoolonglocalparttoolonglocalparttoolonglocalparttoolonglocalparttoolonglocalparttoolonglocalparttoolonglocalparttoolonglocalparttoolonglocalparttoolonglocalparttoolonglocalparttoolonglocalparttoolonglocalpar",
    "example@toolonglocalparttoolonglocalparttoolonglocalparttoolonglocalpart.co.test",
    "example@toolonglocalparttoolonglocalparttoolonglocalparttoolonglocalpart.test.co.test",
    "example@test.toolonglocalparttoolonglocalparttoolonglocalparttoolonglocalpart.co.test",
    "test@email*a.test",
    "test@email!a.test",
    "test@email&a.test",
    "test@email^a.test",
    "test@email%a.test",
    "test@email\$a.test",
    "test@email`a.test",
    "test@email|a.test",
    "test@email~a.test",
    "test@email{a.test",
    "test@email}a.test",
    "test@email=a.test",
    "test@email+a.test",
    "test@email_a.test",
    "test@email¡a.test",
    "test@email?a.test",
    "test@email#a.test",
    "test@email¨a.test",
    "test@email€a.test",
    "test@email£a.test",
    "example@",
    "example@example-.co.test",
    "example@example\x0d.test",
    "example@example-",
    "example@@example.co.test",
    "example@example..co.test",
    "example@.invalid",
    "example@-invalid",
    "example@comment)invalid",
    "example@invalid(comment))",
    "example@(comment))example.test",
    "example@[[]",
    "example@exa\x0dmple.co.test",
    "example@[\x0d]",
    "example@exam,ple.test",
    "test@example.test'",
    "example@ъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъъ.test",
    "example@a4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4t.test",
    "example@a4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4ta4t",
    "example@invalid.example(examplecomment).test",
    "example@[192.0.2.1]",
    "example@[IPv6:2001:0db8:85a3:0000:0000:8a2e:0370:7334]",
    "example@[IPv6:2001:0db8:85a3:0000:0000:8a2e:0370::]",
    "example@[IPv6:2001:0db8:85a3:0000:0000:8a2e:0370:7334::]",
    "example@[IPv6:2001:db8::1::1]",
    "example@[\x0a]",
    "example@[2001:db8::1]",
    "example@[::192.0.2.178]",
    "example@[IPv6::2001:0db8:85a3:0000:0000:8a2e:0370:7334]",
    "example@[IPv6:z001:0db8:85a3:0000:0000:8a2e:0370:7334]",
    "example@[IPv6:2001:0db8:85a3:0000:0000:8a2e:0370:]",
    "example@exƒample.test",
];
foreach ($vectors as $i => $vector) {
    $address(sprintf('vector %d', $i + 1), $vector);
}

foreach ([63, 64, 65] as $n) {
    $address("local part of $n", str_repeat('a', $n).'@example.test');
}
foreach ([253, 254, 255] as $n) {
    $address("$n bytes", str_repeat('a', $n - 13).'@example.test');
}
$address('254 bytes of two-byte characters', str_repeat('é', 120).'a@example.test');
$address('255 bytes of two-byte characters', str_repeat('é', 121).'@example.test');
foreach ([254, 255] as $n) {
    $row("max:255 beside, $n bytes", ['address' => 'a@example.test', 'bounded' => str_repeat('a', $n - 5).'@test']);
}
$row('max:255 beside, 255 bytes of 134 characters', ['address' => 'a@example.test', 'bounded' => str_repeat('é', 121).'@example.test']);
$row('max:255 beside, 256 bytes', ['address' => 'a@example.test', 'bounded' => str_repeat('a', 251).'@test']);
$row('max:255 beside, a number', ['address' => 'a@example.test', 'bounded' => 5]);
foreach ([63, 64] as $n) {
    $address("first label of $n", 'a@'.str_repeat('b', $n).'.test');
    $address("only label of $n", 'a@'.str_repeat('b', $n));
}
foreach ([62, 63] as $n) {
    $address("second label of $n", 'a@example.'.str_repeat('b', $n).'.test');
}
foreach ([57, 58] as $n) {
    $address("first label of $n é", 'a@'.str_repeat('é', $n).'.test');
    $address("second label of $n é", 'a@example.'.str_repeat('é', $n).'.test');
}
foreach ([16, 17] as $n) {
    $address("label of 40 b and $n é", 'a@'.str_repeat('b', 40).str_repeat('é', $n).'.test');
}

for ($c = 0; $c < 0x80; $c++) {
    if ($c === 0x0A || $c === 0x0D) {
        continue;
    }
    $byte = sprintf('%02x', $c);
    $address("byte $byte in the local part", 'a'.chr($c).'b@example.test');
    $address("byte $byte in the domain", 'a@exam'.chr($c).'ple.test');
    $address("byte $byte quoted", '"a'.chr($c).'b"@example.test');
}

foreach ([
    'plain' => 'a@example.test',
    'dotted local part' => 'a.b.c@example.test',
    'leading dot' => '.a@example.test',
    'trailing dot' => 'a.@example.test',
    'consecutive dots' => 'a..b@example.test',
    'domain leading dot' => 'a@.example.test',
    'domain trailing dot' => 'a@example.test.',
    'domain consecutive dots' => 'a@example..test',
    'domain leading hyphen' => 'a@-example.test',
    'domain hyphen before dot' => 'a@example-.test',
    'domain hyphen after dot' => 'a@example.-test',
    'domain inner hyphens' => 'a@ex--ample.test',
    'domain trailing hyphen' => 'a@example.test-',
    'single label' => 'a@test',
    'no at' => 'example.test',
    'at only' => '@',
    'no local part' => '@example.test',
    'no domain' => 'a@',
    'two ats' => 'a@b@example.test',
    'consecutive ats' => 'a@@example.test',
    'quoted' => '"a"@example.test',
    'quoted empty' => '""@example.test',
    'quoted at' => '"a@b"@example.test',
    'quoted escaped quote' => '"a\\"b"@example.test',
    'quoted escaped backslash' => '"a\\\\b"@example.test',
    'quoted escaped tab' => "\"a\\\tb\"@example.test",
    'quoted escaped nul' => "\"a\\\x00b\"@example.test",
    'quoted unclosed' => '"ab@example.test',
    'quoted then text' => '"a"b@example.test',
    'text then quoted' => 'a"b"@example.test',
    'quoted then dot' => '"a".b@example.test',
    'two quoted' => '"a""b"@example.test',
    'quoted ending in backslash' => '"a\\"@example.test',
    'quote in domain' => 'a@"example".test',
    'escaped letter' => 'a\\b@example.test',
    'escaped space' => 'a\\ b@example.test',
    'escaped at' => 'a\\@b@example.test',
    'backslash before at' => 'a\\@example.test',
    'escaped dot' => 'a\\.b@example.test',
    'space before at' => 'a @example.test',
    'space after at' => 'a@ example.test',
    'space before letter' => 'a b@example.test',
    'tab before at' => "a\t@example.test",
    'space in domain' => 'a@exam ple.test',
    'space before domain dot' => 'a@example .test',
    'comment' => 'a(b)@example.test',
    'comment first' => '(a)b@example.test',
    'comment between' => 'a(b)c@example.test',
    'comment nested' => 'a(b(c))@example.test',
    'comment unclosed' => 'a(b@example.test',
    'comment nested unclosed' => 'a((b)@example.test',
    'comment unopened' => 'a)b@example.test',
    'comment closed twice' => 'a(b))@example.test',
    'comment holding at' => 'a(b@c)@example.test',
    'comment holding space' => 'a(b c)@example.test',
    'domain comment first' => 'a@(b)example.test',
    'domain comment inside' => 'a@exam(b)ple.test',
    'domain comment before dot' => 'a@example(b).test',
    'domain comment last' => 'a@example.test(b)',
    'domain comment nested' => 'a@((b)c)example.test',
    'domain comment unclosed' => 'a@(bexample.test',
    'domain comment unopened' => 'a@b)example.test',
    'literal ipv4' => 'a@[192.0.2.1]',
    'literal ipv6' => 'a@[IPv6:2001:db8::1]',
    'literal ipv6 with ipv4' => 'a@[IPv6:2001:db8::192.0.2.1]',
    'literal ipv6 lower case tag' => 'a@[ipv6:2001:db8::1]',
    'literal ipv6 without tag' => 'a@[2001:db8::1]',
    'literal empty' => 'a@[]',
    'literal text' => 'a@[some text]',
    'literal open bracket' => 'a@[192.0.2.[1]',
    'literal backslash' => 'a@[192.0.2\\.1]',
    'literal nul' => "a@[192.0.2.1\x00]",
    'literal tab' => "a@[192.0.2.1\t]",
    'literal quote' => 'a@[192.0"2.1]',
    'literal unclosed' => 'a@[192.0.2.1',
    'literal then text' => 'a@[192.0.2.1]a',
    'literal then dot' => 'a@[192.0.2.1].test',
    'literal after a label' => 'a@example[192.0.2.1]',
    'literal after a dot' => 'a@example.[192.0.2.1]',
    'literal two' => 'a@[192.0.2.1][192.0.2.2]',
    'close bracket in domain' => 'a@example].test',
    'local part of digits' => '12345@example.test',
    'domain of digits' => 'a@192.0.2.1',
    'IPv6 in local part' => 'IPv6@example.test',
    'double colon in local part' => 'a::b@example.test',
    'letters then 4' => 'ab4c@example.test',
    'letters then 46' => 'a@ab46c.test',
    'nul in local part' => "a\x00b@example.test",
    'nul in domain' => "a@exam\x00ple.test",
    'del in local part' => "a\x7fb@example.test",
    'utf-8 local part' => 'ñandú@example.test',
    'greek local part' => 'δοκιμή@example.test',
    'cjk local part' => '用户@example.test',
    'utf-8 domain' => 'a@bücher.test',
    'cyrillic domain' => 'a@пример.test',
    'cjk domain' => 'a@例え.test',
    'utf-8 domain with hyphen' => 'a@ñ-x.test',
    'combining mark in local part' => "e\u{0301}@example.test",
    'combining mark in domain' => "a@e\u{0301}xample.test",
    'emoji in local part' => "a\u{1F600}@example.test",
    'emoji in domain' => "a@ex\u{1F600}ample.test",
    'euro in local part' => 'a€@example.test',
    'no-break space in local part' => "a\u{00A0}b@example.test",
    'no-break space in domain' => "a@exam\u{00A0}ple.test",
    'line separator in local part' => "a\u{2028}b@example.test",
    'line separator in domain' => "a@exam\u{2028}ple.test",
    'zero-width space' => "a\u{200B}b@example.test",
    'soft hyphen' => "a\u{00AD}b@example.test",
    'byte order mark' => "a\u{FEFF}b@example.test",
    'private use' => "a\u{E000}b@example.test",
    'unassigned' => "a\u{0378}b@example.test",
    'inverted question mark in local part' => 'a¿b@example.test',
    'inverted question mark in domain' => 'a@exam¿ple.test',
    'inverted exclamation mark in local part' => 'a¡b@example.test',
    'fullwidth at' => 'a＠example.test',
    'ideographic space in domain' => "a@exam\u{3000}ple.test",
    'kelvin sign in local part' => "\u{212A}@example.test",
    'kelvin sign then 4' => "a\u{212A}4b@example.test",
    'long s then 6' => "a\u{017F}6@example.test",
    'kelvin sign in domain' => "a@\u{212A}6.test",
    'kelvin sign before IPv6' => "a@b\u{212A}IPv6.test",
    'long s before IPv6' => "a@b\u{017F}IPv6.test",
    'assigned since unicode 14 in local part' => "a\u{088F}b@example.test",
    'assigned since unicode 14 in domain' => "a@exam\u{A7CB}ple.test",
    'cjk assigned since unicode 14' => "a@\u{31350}.test",
    'assigned in unicode 14' => "a\u{0870}b@example.test",
    'domain comment holding a dot' => 'a@(b.c)example.test',
    'IPv6 in domain' => 'a@IPv6.test',
    'lower case ipv6 in domain' => 'a@ipv6.test',
    'double colon in domain' => 'a@exam::ple.test',
    'mixed label of 63 in Punycode' => 'a@ÿνηðрοэσμèοáэвθþùyэηθэуτóþτóδтáψèôνå.test',
    'mixed label of 64 in Punycode' => 'a@ÿνηðрοэσμèοáэвθþùyэηθэуτóþτóδтáψèôνåð.test',
] as $name => $value) {
    $address($name, $value);
}

foreach ([
    'number' => 5,
    'float' => 1.5,
    'true' => true,
    'false' => false,
    'null' => null,
    'empty list' => [],
    'list' => ['a@example.test'],
    'object' => ['a' => 'a@example.test'],
    'empty string' => '',
    'spaces' => '   ',
    'padded' => '  a@example.test  ',
    'padded with tabs and nul' => "\t\x00a@example.test\x0b",
    'padded with no-break spaces' => "\u{00A0}a@example.test\u{00A0}",
    '254 bytes after padding' => '  '.str_repeat('a', 241).'@example.test  ',
    'trailing cr' => "a@example.test\r",
    'leading lf' => "\na@example.test",
    'lf in local part' => "a\nb@example.test",
    'cr in domain' => "a@exam\rple.test",
    'crlf in local part' => "a\r\nb@example.test",
    'lf in comment' => "a(\n)@example.test",
    'cr in comment' => "a(\r)@example.test",
    'lf in literal' => "a@[192.0.2.1\n]",
    'escaped lf quoted' => "\"a\\\nb\"@example.test",
] as $name => $value) {
    $address($name, $value);
}

file_put_contents($emailFile, json_encode(['rows' => $rows], JSON_PRETTY_PRINT | $flags)."\n");

// Labels whose Punycode form UTS #46 makes longer or shorter, or turns away, across 63 bytes.
$rows = [];
foreach ([
    'label UTS 46 maps from ß to ss' => 'a@'.str_repeat('ß', 32).'.test',
    'label UTS 46 maps from full width' => 'a@'.str_repeat('ｂ', 60).'.test',
    'label holding a character UTS 46 ignores' => 'a@'.str_repeat('é', 55).str_repeat("\u{FE00}", 4).'.test',
    'label holding a character UTS 46 disallows' => 'a@'.str_repeat('é', 60)."\u{2028}.test",
    'label starting with a combining mark' => "a@\u{0301}".str_repeat('é', 60).'.test',
    'label starting with xn--' => 'a@xn--'.str_repeat('é', 60).'.test',
    'label split by an ideographic full stop' => 'a@'.str_repeat('é', 40)."\u{3002}".str_repeat('é', 40).'.test',
    'label NFC composes' => 'a@'.str_repeat("e\u{0301}", 30).'.test',
] as $name => $value) {
    $address($name, $value);
}
file_put_contents($divergentFile, json_encode(['rows' => $rows], JSON_PRETTY_PRINT | $flags)."\n");

$invalid = [];
$start = null;
for ($c = 0; $c <= 0x110000; $c++) {
    $in = $c <= 0x10FFFF && ($c < 0xD800 || $c > 0xDFFF) && ! preg_match('/[^\p{S}\p{C}\p{Cc}]+/iu', mb_chr($c, 'UTF-8'));
    if ($in && $start === null) {
        $start = $c;
    } elseif (! $in && $start !== null && ($c < 0xD800 || $c > 0xDFFF)) {
        $invalid[] = sprintf('%04X-%04X', $start, $c - 1);
        $start = null;
    }
}
file_put_contents($charsFile, json_encode([
    'php' => PHP_VERSION,
    'pcre2' => explode(' ', PCRE_VERSION)[0],
    'invalid' => $invalid,
], JSON_PRETTY_PRINT)."\n");
