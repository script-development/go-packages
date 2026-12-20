<?php

namespace App\Http\Requests;

class KnownRosterTeamRequest extends RosterTeamRequest
{
    use KnownFields;

    const DECLARED = ['teams.*.name', 'teams.*.days.*', 'teams.*.slots.*.day', 'teams.*.slots.*.open'];
}
