<?php

namespace App\Http\Requests;

class KnownEntryRequest extends EntryRequest
{
    use KnownFields;

    const DECLARED = ['kind', 'group', 'bay', 'weight', 'readings.*.label', 'readings.*.value', 'mark.code', 'mark.level'];
}
