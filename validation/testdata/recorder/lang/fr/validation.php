<?php

$catalog = json_decode(file_get_contents(__DIR__.'/../../../app-rules-catalog.json'), true, 512, JSON_THROW_ON_ERROR);

return [
    ...$catalog['lines'],
    'attributes' => array_column($catalog['attributes'], 1, 0),
    'custom' => array_column($catalog['custom'], 1, 0),
];
