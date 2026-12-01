<?php

namespace App\Http\Requests;

class KnownCrateRequest extends CrateRequest
{
    use KnownFields;

    const DECLARED = ['crate'];
}
