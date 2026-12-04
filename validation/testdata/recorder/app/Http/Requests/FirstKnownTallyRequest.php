<?php

namespace App\Http\Requests;

class FirstKnownTallyRequest extends FirstTallyRequest
{
    use KnownFields;

    const DECLARED = ['code', 'note', 'notches.*.name', 'notches.*.qty', 'size'];
}
