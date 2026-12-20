<?php

namespace App\Http\Requests;

class KnownRosterRequest extends RosterRequest
{
    use KnownFields;

    const DECLARED = ['names.*', 'ids.*', 'codes.*'];
}
