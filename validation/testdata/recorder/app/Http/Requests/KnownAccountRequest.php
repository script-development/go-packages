<?php

namespace App\Http\Requests;

class KnownAccountRequest extends AccountRequest
{
    use KnownFields;

    const DECLARED = [
        'pin', 'pin_confirmation', 'code', 'code_confirmation', 'tag', 'tag_repeat',
        'keys.*.secret', 'keys.*.secret_confirmation', 'password', 'password_confirmation',
    ];
}
