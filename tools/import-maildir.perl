#!/usr/bin/env perl
# Imports the messages of a Maildir into a public-inbox, and removes each
# file once the inbox holds its message.
#
#   import-maildir.perl <inbox name> <maildir>
#
# The inbox is looked up by name in the public-inbox config ($PI_CONFIG).
#
# public-inbox ships public-inbox-mda and public-inbox-watch for delivery.
# public-inbox-mda starts one Perl process per message, which is too slow
# for an archive of millions, and public-inbox-watch is a daemon, which is
# awkward for a batch. This script calls the importer both of them use, in
# one process, and reads the files in the order of their names. "nixlore
# mail" names a file after the date of its message, so the inbox numbers
# its articles in the order they were written.
use strict;
use v5.10.1;
use PublicInbox::Config;
use PublicInbox::InboxWritable;
use PublicInbox::Eml;

# The directories of a Maildir that hold delivered messages.
my @MAILDIR_SUBDIRS = qw(new cur);

# How often progress is reported, in messages.
my $PROGRESS_EVERY = 5000;

# Exit status for a command that was called wrongly.
my $EXIT_USAGE = 2;

if (@ARGV != 2) {
	say STDERR "usage: import-maildir.perl <inbox name> <maildir>";
	exit $EXIT_USAGE;
}
my ($name, $maildir) = @ARGV;

# The inbox has to exist already: public-inbox-init creates one.
my $config = PublicInbox::Config->new;
my $inbox = $config->lookup_name($name)
	or die "no inbox named '$name' in the public-inbox config\n";
my $importer = PublicInbox::InboxWritable->new($inbox)->importer(1);

# Every file of the Maildir, in the order of the file names.
my @paths;
for my $subdir (@MAILDIR_SUBDIRS) {
	my $dir = "$maildir/$subdir";
	opendir(my $handle, $dir) or die "$dir is not readable: $!\n";
	push @paths, map { "$dir/$_" } grep { !/^\./ } readdir($handle);
	closedir($handle);
}
@paths = sort {
	(($a =~ m{([^/]+)\z})[0]) cmp (($b =~ m{([^/]+)\z})[0])
} @paths;

# Import each message. The importer answers nothing for a message the
# inbox already holds with the same content, which is how a thread that
# was converted a second time adds only its new messages.
my ($added, $known) = (0, 0);
my @imported;
for my $path (@paths) {
	open(my $handle, '<', $path) or die "$path is not readable: $!\n";
	my $content = do { local $/; <$handle> };
	close($handle);

	if (defined $importer->add(PublicInbox::Eml->new(\$content))) {
		$added++;
	} else {
		$known++;
	}
	push @imported, $path;

	my $total = $added + $known;
	say STDERR "imported $total of " . scalar(@paths) if $total % $PROGRESS_EVERY == 0;
}

# The files go only after the importer has committed, so a run that is
# interrupted imports them again.
$importer->done;
unlink(@imported);
say STDERR "added $added messages to $name, $known were already there";
