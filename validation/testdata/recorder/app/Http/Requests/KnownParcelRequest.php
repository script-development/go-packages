<?php

namespace App\Http\Requests;

class KnownParcelRequest extends ParcelRequest
{
    use KnownFields;

    const DECLARED = ['title', 'size', 'count', 'weight', 'tags.*.label', 'tags.*.count', 'tags.*.code', 'sent_at', 'due_at'];
}
