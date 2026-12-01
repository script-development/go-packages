<?php

namespace App\Http\Requests;

class KnownRoundRequest extends RoundRequest
{
    use KnownFields;

    const DECLARED = ['owner_id', 'round', 'round_label', 'opened_at', 'closed_at'];
}
